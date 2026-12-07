package billing

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"github.com/go-pdf/fpdf"
	"html"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"math"
	"strings"
)

// Both outputs use the same measured text, line breaks, baselines and signature bounds.
type sheet struct {
	pdf     *fpdf.Fpdf
	pages   []string
	svg     strings.Builder
	y, size float64
}

func (s *sheet) page() {
	if s.pdf.PageNo() > 0 {
		s.finish()
	}
	s.pdf.AddPage()
	s.y = 17
}
func (s *sheet) finish() {
	s.pages = append(s.pages, fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 210 %.2f" role="img"><rect width="100%%" height="100%%" fill="white"/>%s</svg>`, s.y+12, s.svg.String()))
	s.svg.Reset()
}
func (s *sheet) room(h float64) {
	if s.y+h > 280 {
		s.page()
	}
}
func (s *sheet) font(size float64) { s.size = size; s.pdf.SetFont("DejaVu", "", size) }
func (s *sheet) text(x, y float64, v string) {
	s.pdf.Text(x, y, v)
	fmt.Fprintf(&s.svg, `<text x="%.3f" y="%.3f" font-family="BillSans,DejaVu Sans,sans-serif" font-size="%.4f" fill="#18231f">%s</text>`, x, y, s.size*25.4/72, html.EscapeString(v))
}
func (s *sheet) rule(x, y, end float64) {
	s.pdf.Line(x, y, end, y)
	fmt.Fprintf(&s.svg, `<path d="M %.3f %.3f H %.3f" stroke="#aebbb5" stroke-width=".25"/>`, x, y, end)
}

// The embedded PDF font uses BMP glyph IDs. Use its replacement glyph
// for supplementary characters instead of indexing outside the width table.
func printable(v string) string {
	return strings.Map(func(r rune) rune {
		if r > 0xffff {
			return '�'
		}
		return r
	}, v)
}
func (s *sheet) paragraph(v string, size float64) {
	if strings.TrimSpace(v) == "" {
		return
	}
	s.font(size)
	for _, p := range strings.Split(strings.ReplaceAll(v, "\r", ""), "\n") {
		for _, line := range s.pdf.SplitText(printable(p), 178) {
			h := size * .49
			s.room(h)
			s.y += h
			s.text(16, s.y, line)
		}
	}
	s.y += 2
}
func (s *sheet) row(cells []string, header bool) {
	widths := []float64{75, 19, 25, 29, 30}
	lines := make([][]string, len(cells))
	height := 1
	s.font(9)
	for i, v := range cells {
		lines[i] = s.pdf.SplitText(v, widths[i]-4)
		if len(lines[i]) > height {
			height = len(lines[i])
		}
	}
	h := float64(height)*4.8 + 4
	s.room(h)
	x := 16.0
	if header {
		s.rule(x, s.y, 194)
	}
	for i, col := range lines {
		for j, line := range col {
			left := x + 1
			if i >= 2 {
				left = x + widths[i] - 1 - s.pdf.GetStringWidth(line)
			}
			s.text(left, s.y+5+4.8*float64(j), line)
		}
		x += widths[i]
	}
	s.y += h
	s.rule(16, s.y, 194)
}

type Output struct {
	PDF   []byte
	Pages []string
}

func Render(d Document, act bool, font, signature []byte, writePDF bool) (Output, error) {
	p := fpdf.New("P", "mm", "A4", "")
	p.SetAutoPageBreak(false, 0)
	p.SetCellMargin(0)
	p.AddUTF8FontFromBytes("DejaVu", "", font)
	if p.Error() != nil {
		return Output{}, p.Error()
	}
	s := sheet{pdf: p}
	s.page()
	p.SetTextColor(24, 35, 31)
	p.SetDrawColor(174, 187, 181)
	p.SetLineWidth(.25)
	title, seller, buyer := "Счёт на оплату", "Продавец", "Покупатель"
	if act {
		title, seller, buyer = "Акт", "Исполнитель", "Заказчик"
	}
	title += " №" + d.Number + " от " + d.Date
	p.SetTitle(title, true)
	s.paragraph(title, 16)
	s.y += 3
	s.paragraph(seller+": "+d.Seller, 11)
	s.paragraph(d.Bank, 9.5)
	s.paragraph(buyer+": "+d.Buyer, 11)
	if act && d.Basis != "" {
		s.paragraph("Основание: "+d.Basis, 10)
	}
	s.y += 4
	s.row([]string{"Наименование", "Ед. изм.", "Кол-во", "Цена, ₽", "Сумма, ₽"}, true)
	for _, l := range d.Lines {
		period := l.Period
		if period == "" {
			period = d.Period
		}
		s.row([]string{l.Name + " за " + period, l.Unit, l.Quantity, l.Price, l.Amount}, false)
	}
	s.y += 4
	s.font(13)
	s.room(10)
	s.y += 6
	s.text(194-p.GetStringWidth("Итого: "+d.Total), s.y, "Итого: "+d.Total)
	s.y += 4
	if d.Words != "" {
		label := "Всего к оплате: "
		if act {
			label = fmt.Sprintf("Всего оказано услуг: %d. На сумму: ", len(d.Lines))
		}
		s.paragraph(label+d.Words+".", 10)
	}
	if act {
		s.paragraph(d.Act, 10)
	}
	s.room(36)
	s.y += 7
	s.font(10)
	s.text(16, s.y, seller)
	if act {
		s.text(118, s.y, buyer)
	}
	if len(signature) > 0 {
		cfg, kind, err := image.DecodeConfig(bytes.NewReader(signature))
		if err != nil {
			return Output{}, err
		}
		scale := math.Min(60/float64(cfg.Width), 16/float64(cfg.Height))
		w, h := scale*float64(cfg.Width), scale*float64(cfg.Height)
		opts := fpdf.ImageOptions{ImageType: kind}
		p.RegisterImageOptionsReader("signature", opts, bytes.NewReader(signature))
		p.ImageOptions("signature", 16, s.y+18-h, w, h, false, opts, 0, "")
		fmt.Fprintf(&s.svg, `<image x="16" y="%.3f" width="%.3f" height="%.3f" href="data:image/%s;base64,%s"/>`, s.y+18-h, w, h, kind, base64.StdEncoding.EncodeToString(signature))
	}
	s.y += 19
	s.rule(16, s.y, 86)
	if act {
		s.rule(118, s.y, 188)
	}
	s.finish()
	var buf bytes.Buffer
	if !writePDF {
		return Output{Pages: s.pages}, p.Error()
	}
	if err := p.Output(&buf); err != nil {
		return Output{}, err
	}
	return Output{buf.Bytes(), s.pages}, nil
}
