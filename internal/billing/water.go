package billing

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

type waterAddress struct{ street, house, room string }
type waterRow struct {
	address waterAddress
	service string
	value   Value
}

var (
	houseRoom        = regexp.MustCompile(`(?:^|[ ,])(?:д(?:ом)?\.? *)?(\d+[а-яa-z]?(?: */ *\d+[а-яa-z]?)?)(?:(?: *, *| +)(?:(?:пом(?:ещение)?|кв(?:артира)?|офис)\.? *№? *)?(\d+[а-яa-z]?))?$`)
	streetMark       = regexp.MustCompile(`(?:^|[ ,])(?:ул|улица)(?:\. *| +|$)`)
	cityPrefix       = regexp.MustCompile(`^(?:г|гор|город)(?:\. *| +)[^ ,]+ +`)
	pointNumber      = regexp.MustCompile(`^\d{6,}$`)
	statementService = regexp.MustCompile(`(?:^| +)(во +(?:хвс|гвс)|хвс)(?: +|$)`)
	columnNumbers    = regexp.MustCompile(`^\s*1\s+2\s+3\s+.*\s+24\s+25\s+26\s*$`)
	impactRow        = regexp.MustCompile(`^\s*\d+\s+(.+?)\s{2,}(.+)$`)
)

func parseWaterAddress(s string) waterAddress {
	s = strings.Join(strings.Fields(strings.ToLower(strings.ReplaceAll(s, "ё", "е"))), " ")
	m := houseRoom.FindStringSubmatchIndex(s)
	if m == nil {
		return waterAddress{}
	}
	a := waterAddress{house: strings.ReplaceAll(s[m[2]:m[3]], " ", "")}
	if m[4] >= 0 {
		a.room = s[m[4]:m[5]]
	}
	prefix := strings.Trim(s[:m[0]], " ,")
	// Only the street, house and premises identify a row in a supplier table.
	if loc := streetMark.FindStringIndex(prefix); loc != nil && loc[1] < len(prefix) {
		prefix = prefix[loc[1]:]
	} else {
		if loc != nil {
			prefix = prefix[:loc[0]]
		}
		prefix = strings.TrimSpace(prefix[strings.LastIndex(prefix, ",")+1:])
		prefix = cityPrefix.ReplaceAllString(prefix, "")
	}
	a.street = strings.Trim(prefix, " ,")
	return a
}

func recognizeWater(text, address string) (map[string]Value, bool) {
	text = strings.ToLower(strings.NewReplacer("\r", "", "\u00a0", " ", "\u202f", " ", "ё", "е", "Ё", "е").Replace(text))
	var rows []waterRow
	seen := map[string]bool{}
	for _, page := range strings.Split(text, "\f") {
		page = strings.TrimSpace(page)
		if seen[page] {
			continue
		}
		switch {
		case strings.Contains(page, "ведомость водопотребления"):
			rows = append(rows, statementRows(page)...)
		case strings.Contains(page, "расчет платы за негативное воздействие"):
			rows = append(rows, impactRows(page)...)
		default:
			continue
		}
		seen[page] = true
	}
	if len(seen) == 0 {
		supplierBill := strings.Contains(text, "самарские") && strings.Contains(text, "коммунальные системы") && strings.Contains(text, "водоотведени")
		return nil, supplierBill
	}
	want := parseWaterAddress(address)
	values := map[string]Value{}
	if want.street == "" {
		return values, true
	}
	// The impact annex can abbreviate a compound house number. Resolve its
	// short form only when the statement identifies a single matching house.
	houses := map[waterAddress]string{}
	shortInAnnex := map[waterAddress]bool{}
	for _, r := range rows {
		key := r.address
		if r.service == "impact" {
			shortInAnnex[key] = true
			continue
		}
		key.house, _, _ = strings.Cut(key.house, "/")
		if house, exists := houses[key]; exists && house != r.address.house {
			houses[key] = "" // Multiple houses share this short form.
		} else {
			houses[key] = r.address.house
		}
	}
	resolve := func(a waterAddress) (waterAddress, bool) {
		house, found := houses[a]
		if shortInAnnex[a] && found {
			a.house = house
		}
		return a, a.house != ""
	}
	locations := map[waterAddress]bool{}
	count := map[string]int{}
	for _, r := range rows {
		a := r.address
		if a.street != want.street || want.room != "" && a.room != want.room {
			continue
		}
		target := want
		target.room = a.room
		target, ok := resolve(target)
		if !ok {
			return nil, true
		}
		a, ok = resolve(a)
		if !ok || a != target {
			continue
		}
		locations[a] = true
		if r.service == "" {
			continue
		}
		count[r.service]++
		if count[r.service] == 1 && r.value.Quantity != "" && r.value.Amount != "" {
			values[r.service] = r.value
		} else {
			delete(values, r.service)
		}
	}
	if len(locations) != 1 {
		return nil, true
	}
	return values, true
}

func impactRows(page string) []waterRow {
	var rows []waterRow
	if !strings.Contains(page, "объем сточных") || !strings.Contains(page, "без ндс") {
		return nil
	}
	for _, line := range strings.Split(page, "\n") {
		m := impactRow.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		a := parseWaterAddress(m[1])
		if a.street == "" {
			continue
		}
		cols := cells.Split(strings.TrimSpace(m[2]), -1)
		var v Value
		if len(cols) == 6 {
			v = Value{numeric(cols[1]), numeric(cols[5])}
		}
		rows = append(rows, waterRow{address: a, service: "impact", value: v})
	}
	return rows
}

// pdftotext -layout preserves visual columns. Count characters, since Cyrillic
// letters occupy more than one byte. Empty cells must stay empty.
func waterColumn(line []rune, start, end int) string {
	return strings.TrimSpace(string(line[min(start, len(line)):min(end, len(line))]))
}

func statementRows(page string) []waterRow {
	table, _, _ := strings.Cut(page, "сводные данные")
	lines := strings.Split(table, "\n")
	var rows []waterRow
	var quantityStart, amountStart int
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		if columnNumbers.MatchString(line) {
			// Midpoint between the numbered shortage (24) and billed volume (25) columns.
			quantityStart = (strings.LastIndex(line, "24") + 2 + strings.LastIndex(line, "25")) / 2
			amountStart = (strings.LastIndex(line, "25") + 2 + strings.LastIndex(line, "26")) / 2
			continue
		}
		if quantityStart == 0 || !pointNumber.MatchString(strings.TrimSpace(line)) || i+1 >= len(lines) {
			continue
		}
		i++
		line = lines[i]
		m := statementService.FindStringSubmatchIndex(line)
		if m == nil {
			continue
		}
		service := "cold"
		if strings.HasPrefix(line[m[2]:m[3]], "во") {
			service = "sewer"
		}
		addrEnd := utf8.RuneCountInString(line[:m[2]])
		addr := strings.TrimSpace(line[:m[2]])
		for i+1 < len(lines) && strings.TrimSpace(lines[i+1]) != "" && !pointNumber.MatchString(strings.TrimSpace(lines[i+1])) {
			i++
			addr += " " + waterColumn([]rune(lines[i]), 0, addrEnd)
		}
		runes := []rune(line)
		// A separate zero charge with no billed volume contributes nothing.
		amount := numeric(waterColumn(runes, amountStart, len(runes)))
		if waterColumn(runes, quantityStart, amountStart) == "" && amount != "" && strings.Trim(amount, "0.") == "" {
			service = "" // Keep the address when checking for multiple premises.
		}
		cols := cells.Split(waterColumn(runes, quantityStart, len(runes)), -1)
		var v Value
		if len(cols) == 2 && (runes[quantityStart-1] == ' ' || runes[quantityStart] == ' ') {
			v = Value{numeric(cols[0]), numeric(cols[1])}
		}
		rows = append(rows, waterRow{address: parseWaterAddress(addr), service: service, value: v})
	}
	return rows
}
