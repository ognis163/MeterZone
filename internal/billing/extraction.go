package billing

import (
	"fmt"
	"strconv"
	"strings"
)

type ExtractionRule struct {
	Enabled                                           bool
	Name, Match, Filter, QuantityColumn, AmountColumn string
	Address                                           bool
}
type ExtractionCandidate struct {
	Address, Row string
	Water        map[string]Value
	Value
}

func (r ExtractionRule) Validate() error {
	if !r.Enabled {
		return nil
	}
	if strings.TrimSpace(r.Name) == "" || strings.TrimSpace(r.Match) == "" || strings.TrimSpace(r.AmountColumn) == "" {
		return fmt.Errorf("Укажите название настройки, текст строки и столбец суммы.")
	}
	for _, s := range []string{r.Name, r.Match, r.Filter, r.QuantityColumn, r.AmountColumn} {
		if len([]rune(s)) > 300 {
			return fmt.Errorf("Настройка распознавания: до 300 символов в поле.")
		}
	}
	return nil
}
func normalized(s string) string {
	return strings.Join(strings.Fields(strings.ToLower(strings.NewReplacer("ё", "е", "Ё", "е", "\u00a0", " ", "\u202f", " ").Replace(s))), " ")
}
func columnIndex(spec string, header []string) int {
	if n, err := strconv.Atoi(strings.TrimSpace(spec)); err == nil {
		if n > 0 && n <= 100 {
			return n - 1
		}
		return -1
	}
	found := -1
	for i, h := range header {
		if normalized(h) == normalized(spec) {
			if found >= 0 {
				return -1
			}
			found = i
		}
	}
	return found
}

// A column number includes the description cell. Preview exposes these cells.
func ApplyExtractionRule(text, address string, rule ExtractionRule) (Recognition, error) {
	if err := rule.Validate(); err != nil {
		return Recognition{}, err
	}
	result := Recognition{}
	var header []string
	seen := map[string]bool{}
	for _, page := range strings.Split(text, "\f") {
		header = nil
		for _, line := range strings.Split(page, "\n") {
			cols := cells.Split(strings.TrimSpace(line), -1)
			if len(cols) < 2 {
				continue
			}
			for _, cell := range cols {
				if normalized(cell) == normalized(rule.AmountColumn) {
					header = cols
					break
				}
			}
			if !strings.Contains(normalized(line), normalized(rule.Match)) {
				continue
			}
			if rule.Filter != "" && !strings.Contains(normalized(line), normalized(rule.Filter)) {
				continue
			}
			if rule.Address && !AddressMatches(cols[0], address, true) {
				continue
			}
			qi, ai := columnIndex(rule.QuantityColumn, header), columnIndex(rule.AmountColumn, header)
			if ai < 0 || ai >= len(cols) || rule.QuantityColumn != "" && (qi < 0 || qi >= len(cols)) {
				continue
			}
			v := Value{Amount: numeric(cols[ai])}
			if qi >= 0 && qi < len(cols) {
				v.Quantity = numeric(cols[qi])
			}
			if v.Amount == "" || rule.QuantityColumn != "" && v.Quantity == "" {
				continue
			}
			key := strings.Join(cols, "|")
			if seen[key] {
				continue
			}
			seen[key] = true
			result.Candidates = append(result.Candidates, ExtractionCandidate{Address: cols[0], Row: line, Value: v})
		}
	}
	if rule.Address {
		var exact []ExtractionCandidate
		for _, candidate := range result.Candidates {
			if AddressMatches(candidate.Address, address, false) {
				exact = append(exact, candidate)
			}
		}
		if len(exact) > 0 {
			result.Candidates = exact
		}
	}
	if len(result.Candidates) == 1 {
		result.Value = result.Candidates[0].Value
	}
	return result, nil
}
func AddressMatches(row, address string, variants bool) bool {
	a, b := parseWaterAddress(row), parseWaterAddress(address)
	if a.street == "" || a.street != b.street || b.room != "" && a.room != b.room {
		return false
	}
	if a.house == b.house {
		return true
	}
	base, _, _ := strings.Cut(a.house, "/")
	return variants && !strings.Contains(b.house, "/") && base == b.house
}

func waterCandidates(text, address, id string) []ExtractionCandidate {
	var rows []waterRow
	for _, page := range strings.Split(normalizedPDF(text), "\f") {
		if strings.Contains(page, "ведомость водопотребления") {
			rows = append(rows, statementRows(page)...)
		}
	}
	var exact, variants []waterAddress
	seen := map[waterAddress]bool{}
	for _, r := range rows {
		a := r.address
		if seen[a] {
			continue
		}
		seen[a] = true
		label := a.street + ", " + a.house
		if a.room != "" {
			label += ", кв. " + a.room
		}
		if AddressMatches(label, address, false) {
			exact = append(exact, a)
		} else if AddressMatches(label, address, true) {
			variants = append(variants, a)
		}
	}
	if len(exact) > 0 {
		variants = exact
	}
	var result []ExtractionCandidate
	for _, a := range variants {
		label := a.street + ", " + a.house
		if a.room != "" {
			label += ", кв. " + a.room
		}
		values, _ := recognizeWater(text, label)
		if values[id].Amount != "" {
			result = append(result, ExtractionCandidate{Address: label, Row: label, Value: values[id], Water: values})
		}
	}
	return result
}
func normalizedPDF(text string) string {
	return strings.ToLower(strings.NewReplacer("\r", "", "\u00a0", " ", "\u202f", " ", "ё", "е", "Ё", "е").Replace(text))
}
