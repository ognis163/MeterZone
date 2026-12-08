package billing

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

type cappedBuffer struct{ bytes.Buffer }

func (b *cappedBuffer) Write(p []byte) (int, error) {
	if b.Len()+len(p) > 4<<20 {
		return 0, errors.New("слишком большой текст PDF")
	}
	return b.Buffer.Write(p)
}

type Recognition struct {
	Candidates []ExtractionCandidate
	Value
	Water        map[string]Value `json:",omitempty"`
	AddressTable bool             `json:",omitempty"`
}

func ExtractText(ctx context.Context, data []byte) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "pdftotext", "-f", "1", "-l", "20", "-layout", "-enc", "UTF-8", "-", "-")
	cmd.Stdin = bytes.NewReader(data)
	var out cappedBuffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("не удалось извлечь текст PDF")
	}
	if strings.TrimSpace(out.String()) == "" {
		return "", errors.New("В PDF нет текста. Для скана загрузите PDF с распознанным текстом.")
	}
	return out.String(), nil
}
func Recognize(ctx context.Context, id, address string, data []byte) (Recognition, error) {
	return RecognizeWithRule(ctx, id, address, data, ExtractionRule{})
}
func RecognizeWithRule(ctx context.Context, id, address string, data []byte, rule ExtractionRule) (Recognition, error) {
	text, err := ExtractText(ctx, data)
	if err != nil {
		return Recognition{}, err
	}
	if rule.Enabled {
		return ApplyExtractionRule(text, address, rule)
	}
	if id == "cold" || id == "impact" || id == "sewer" {
		if water, ok := recognizeWater(text, address); ok {
			result := Recognition{Value: water[id], Water: water, AddressTable: true}
			if water[id].Amount == "" {
				result.Candidates = waterCandidates(text, address, id)
				if len(result.Candidates) == 1 {
					result.Value = result.Candidates[0].Value
					result.Water = result.Candidates[0].Water
				}
			}
			return result, nil
		}
	}
	return Recognition{Value: recognizeText(id, text)}, nil
}

var cells = regexp.MustCompile(`\s{2,}|\t`)
var number = regexp.MustCompile(`^\d+(?: \d{3})*(?:[.,]\d+)?$`)
var labels = map[string]*regexp.Regexp{
	"heat":   regexp.MustCompile(`^отопление(?:\s|,|$)`),
	"hot":    regexp.MustCompile(`^(?:горячая вода|горячее водоснабжение|гвс)(?:\s|,|$)`),
	"cold":   regexp.MustCompile(`^(?:холодная вода|холодное водоснабжение|хвс)(?:\s|,|$)`),
	"impact": regexp.MustCompile(`^(?:негативное воздействие|плата за негативное воздействие)(?:\s|,|$)`),
	"sewer":  regexp.MustCompile(`^(?:канализация|водоотведение)(?:\s|,|$)`),
}

func numeric(s string) string {
	s = strings.TrimSpace(s)
	if !number.MatchString(s) {
		return ""
	}
	return strings.NewReplacer(" ", "", ",", ".").Replace(s)
}
func recognizeText(id, text string) Value {
	text = strings.ToLower(strings.NewReplacer("\u00a0", " ", "\u202f", " ", "\r", "").Replace(text))
	var result Value
	matches := 0
	var header []string
	for _, line := range strings.Split(text, "\n") {
		cols := cells.Split(strings.TrimSpace(line), -1)
		if strings.Contains(line, "колич") || strings.Contains(line, "объем") || strings.Contains(line, "объём") {
			header = cols
		}
		if len(cols) < 2 {
			continue
		}
		if id == "power_bill" || id == "power_advance" {
			// Each upload is the corresponding supplier invoice (final or advance).
			// Only use its explicit payable total, never a usage or VAT subtotal.
			if strings.TrimRight(cols[0], ":") == "итого к оплате" {
				matches++
				if len(cols) == 2 {
					result.Amount = numeric(cols[1])
				} else if len(cols) == 4 && strings.Contains(text, "всего с ндс") && strings.Contains(text, "без ндс") {
					result.Amount = numeric(cols[3])
				}
			}
			continue
		}
		if id == "power" {
			if strings.TrimSpace(cols[0]) != "итого начислено" {
				continue
			}
			matches++
			// The SamGES total has quantity, net, VAT and gross. A missing column
			// must never turn net or VAT into a charge.
			if len(cols) == 5 {
				result.Quantity = numeric(cols[1])
				result.Amount = numeric(cols[4])
			}
			continue
		}
		re := labels[id]
		if re == nil || !re.MatchString(cols[0]) {
			continue
		}
		matches++
		if len(cols) == 11 && strings.Contains(text, "норматив/") && strings.Contains(text, "перерасчет") && strings.Contains(text, "начислено") {
			result = Value{numeric(cols[4]), numeric(cols[6])}
			continue
		}
		// Simpler utility tables have a single header row. Only take columns
		// whose heading identifies the meaning; skip balances, tariffs and totals due.
		if len(header) == len(cols) {
			for i, h := range header {
				switch {
				case strings.HasPrefix(h, "колич"), strings.HasPrefix(h, "объём"), strings.HasPrefix(h, "объем"):
					result.Quantity = numeric(cols[i])
				case strings.HasPrefix(h, "начислено"), strings.HasPrefix(h, "сумма начисления"):
					result.Amount = numeric(cols[i])
				}
			}
		}
	}
	if matches != 1 {
		return Value{}
	}
	return result
}
