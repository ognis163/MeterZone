package web

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"image"
	"image/png"
	"indextro/internal/billing"
	mailer "indextro/internal/mail"
	"indextro/internal/model"
	"indextro/internal/store"
	"io"
	"mime"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type billRequest struct {
	obj model.Object
	p   model.Period
	b   store.BillingSettings
}
type billAction func(http.ResponseWriter, *http.Request, billRequest) error

func (s *Server) billingRoutes(mux *http.ServeMux) {
	route := func(pattern string, fn billAction) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			id, ok := parseID(r, "id")
			if !ok {
				http.NotFound(w, r)
				return
			}
			obj, err := s.Store.Object(id)
			if err != nil {
				http.NotFound(w, r)
				return
			}
			p := model.PeriodNow(s.Loc)
			if m := r.PathValue("month"); m != "" {
				p, err = model.ParsePeriod(m)
				if err != nil || m != p.String() {
					http.NotFound(w, r)
					return
				}
			} else {
				p = s.periodParam(r, "m", p)
			}
			b, err := s.Store.BillingSettings(id, p)
			if err != nil {
				http.Error(w, "Не удалось прочитать настройки", 500)
				return
			}
			w.Header().Set("Cache-Control", "no-store")
			r.Body = http.MaxBytesReader(w, r.Body, 32<<20)
			if err = fn(w, r, billRequest{obj, p, b}); err != nil {
				http.Error(w, err.Error(), 400)
			}
		})
	}
	route("GET /objects/{id}/billing", s.billSetup)
	route("POST /objects/{id}/billing", s.billSaveSetup)
	route("POST /objects/{id}/billing/test-recognition", s.billTestRecognition)
	route("GET /objects/{id}/billing/signature", s.billSignature)
	const path = "/o/{id}/billing/{month}"
	route("GET "+path, s.billMonth)
	route("GET "+path+"/edit", s.billEdit)
	route("POST "+path+"/edit", s.billEdit)
	route("POST "+path+"/delete", s.billDelete)
	route("POST "+path+"/recognize/{kind}", s.billRecognize)
	route("POST "+path+"/preview", s.billPreview)
	route("POST "+path+"/issue", s.billIssue)
	route("POST "+path+"/payment", s.billPayment)
	route("POST "+path+"/files", s.billDraftFiles)
	route("GET "+path+"/files/{file}", s.billDownload)
	route("GET "+path+"/print", s.billPrint)
	route("POST "+path+"/mail", s.billMail)
}
func (s *Server) billPayment(w http.ResponseWriter, r *http.Request, q billRequest) error {
	raw := r.PostFormValue("paid")
	if raw != "1" && raw != "0" {
		return errors.New("укажите статус оплаты счёта")
	}
	err := s.Store.SetReviewedBillingPaid(q.obj.ID, q.p.String(), raw == "1", r.PostFormValue("revision"))
	if errors.Is(err, sql.ErrNoRows) {
		http.Error(w, "Счёт за этот месяц ещё не сформирован", http.StatusNotFound)
		return nil
	}
	if err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
func (q billRequest) path() string { return fmt.Sprintf("/o/%d/billing/%s", q.obj.ID, q.p) }
func (q billRequest) token() string {
	c, _ := json.Marshal(q.b.Config)
	h := sha256.New()
	h.Write(c)
	h.Write(q.b.Signature)
	fmt.Fprint(h, q.obj.Title(), "/", q.b.Next)
	return fmt.Sprintf("%x", h.Sum(nil))
}

type setupData struct {
	Base
	Object       model.Object
	Month        string
	Settings     store.BillingSettings
	Services     []billing.Service
	RuleServices []billing.Service
}

func (s *Server) billSetup(w http.ResponseWriter, r *http.Request, q billRequest) error {
	s.render(w, 200, "billing_setup", setupData{Base: s.base("Конструктор счёта и акта", "objects"), Object: q.obj, Month: q.p.String(), Settings: q.b, Services: billing.Services, RuleServices: append(append([]billing.Service{}, billing.Services...), billing.Service{ID: "power_bill", Name: "Счёт за электроэнергию"}, billing.Service{ID: "power_advance", Name: "Аванс за электроэнергию"})})
	return nil
}
func (s *Server) billSignature(w http.ResponseWriter, r *http.Request, q billRequest) error {
	if len(q.b.Signature) == 0 {
		http.NotFound(w, r)
		return nil
	}
	w.Header().Set("Content-Type", "image/png")
	_, err := w.Write(q.b.Signature)
	return err
}
func (s *Server) billSaveSetup(w http.ResponseWriter, r *http.Request, q billRequest) error {
	if err := r.ParseMultipartForm(3 << 20); err != nil {
		return err
	}
	defer r.MultipartForm.RemoveAll()
	val := func(k string) string { return strings.TrimSpace(r.PostFormValue(k)) }
	c := billing.Config{Enabled: val("enabled") == "on", Seller: val("seller"), Bank: val("bank"), Buyer: val("buyer"), Basis: val("basis"), Act: val("act"), Email: val("email"), Subject: val("subject"), Body: val("body"), Services: r.MultipartForm.Value["service"]}
	c.RecognitionRules = map[string]billing.ExtractionRule{}
	for _, id := range []string{"power", "power_bill", "power_advance", "heat", "hot", "cold", "impact", "sewer"} {
		rule := readExtractionRule(r, id)
		if err := rule.Validate(); err != nil {
			return err
		}
		c.RecognitionRules[id] = rule
	}
	c.PowerWithAdvance = val("power_mode") == "with_advance"
	c.Start, _ = strconv.Atoi(val("start"))
	if q.b.Issued {
		c.Start = q.b.Config.Start
	}
	if c.Start < 1 || c.Start > billing.MaxNumber {
		return errors.New("стартовый номер должен быть от 1 до 999999999")
	}
	if len(c.Services) != len(c.Rows()) || c.Enabled && (len(c.Services) == 0 || c.Seller == "" || c.Buyer == "") {
		return errors.New("Укажите исполнителя, заказчика и услуги.")
	}
	for _, v := range []string{c.Seller, c.Buyer, c.Bank, c.Basis, c.Act, c.Body, c.Subject} {
		if len([]rune(v)) > 3000 {
			return errors.New("слишком длинный текст (до 3000 символов)")
		}
	}
	if !validEmail(c.Email) || strings.ContainsAny(c.Subject, "\r\n") {
		return errors.New("проверьте адрес и тему письма")
	}
	var sig []byte
	file, _, err := r.FormFile("signature")
	if err == nil {
		defer file.Close()
		raw, err := io.ReadAll(io.LimitReader(file, 4<<20+1))
		if err != nil || len(raw) > 4<<20 {
			return errors.New("подпись должна быть не больше 4 МБ")
		}
		cfg, kind, err := image.DecodeConfig(bytes.NewReader(raw))
		if err != nil || (kind != "png" && kind != "jpeg") || int64(cfg.Width)*int64(cfg.Height) > 8000000 {
			return errors.New("загрузите подпись PNG или JPEG до 8 мегапикселей")
		}
		img, _, err := image.Decode(bytes.NewReader(raw))
		if err != nil {
			return err
		}
		var buf bytes.Buffer
		if err = png.Encode(&buf, img); err != nil {
			return err
		}
		sig = buf.Bytes()
	} else if !errors.Is(err, http.ErrMissingFile) {
		return err
	}
	if err = s.Store.SaveBillingSettings(q.obj.ID, c, sig); err != nil {
		return err
	}
	s.redirect(w, r, fmt.Sprintf("/?object=%d&m=%s", q.obj.ID, q.p))
	return nil
}

type monthData struct {
	Base
	Object                                     model.Object
	Rows                                       []billing.CalculationRow
	Month, Date, Path, Token, Folder, Revision string
	Saved                                      bool
	Doc                                        billing.Document
	Files                                      []string
	Views                                      [2][]template.HTML
}

func pagesHTML(p []string) []template.HTML {
	out := make([]template.HTML, len(p))
	for i, v := range p {
		out[i] = template.HTML(v)
	}
	return out
}
func (s *Server) views(doc billing.Document, sig []byte) ([2][]template.HTML, error) {
	var pages [2][]template.HTML
	for i := range pages {
		out, err := billing.Render(doc, i == 1, s.Font, sig, false)
		if err != nil {
			return pages, err
		}
		pages[i] = pagesHTML(out.Pages)
	}
	return pages, nil
}
func zipReader(pack store.BillingPackage) (*zip.Reader, error) {
	return zip.NewReader(bytes.NewReader(pack.Archive), int64(len(pack.Archive)))
}
func (s *Server) billMonth(w http.ResponseWriter, r *http.Request, q billRequest) error {
	d := monthData{Base: s.base("Счёт и акт", "home"), Object: q.obj, Month: q.p.String(), Path: q.path(), Token: q.token()}
	pack, err := s.Store.PublishedBillingPackage(q.obj.ID, d.Month)
	if err == nil {
		d.Saved = true
		d.Doc = pack.Document
		d.Revision, err = documentRevision(d.Doc)
		if err != nil {
			return err
		}
		d.Doc.PrepareMail(q.b.Config, q.p)
		d.Folder = s.Store.BillingFolder(q.obj.ID, d.Doc)
		d.Views, err = s.views(d.Doc, pack.Signature)
		if err != nil {
			return err
		}
		z, err := zipReader(pack)
		if err != nil {
			return err
		}
		for _, f := range z.File {
			d.Files = append(d.Files, f.Name)
		}
	} else if errors.Is(err, sql.ErrNoRows) {
		if !q.b.Config.Enabled {
			return errors.New("включите формирование в конструкторе объекта")
		}
		d.Date = time.Date(q.p.Year, time.Month(q.p.Month)+1, 0, 0, 0, 0, 0, s.Loc).Format("2006-01-02")
		d.Rows = q.b.Config.CalculationRows(q.p)
		d.Doc, err = billing.NewDocument(q.b.Config, q.obj.Title(), q.p, d.Date, q.b.Next, nil, false)
		if err != nil {
			return err
		}
		d.Views, err = s.views(d.Doc, q.b.Signature)
		if err != nil {
			return err
		}
	} else {
		return err
	}
	s.render(w, 200, "billing_month", d)
	return nil
}
func (s *Server) billRecognize(w http.ResponseWriter, r *http.Request, q billRequest) error {
	kind := r.PathValue("kind")
	available := false
	for _, row := range q.b.Config.CalculationRows(q.p) {
		if row.ID == kind {
			available = true
		}
	}
	if !q.b.Config.Enabled || !available {
		return errors.New("услуга не выбрана")
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, 12<<20+1))
	if err != nil || len(data) > 12<<20 || http.DetectContentType(data) != "application/pdf" {
		return errors.New("выберите PDF до 12 МБ")
	}
	address := strings.TrimSpace(q.obj.Address)
	if address == "" {
		address = q.obj.Name
	}
	v, err := billing.RecognizeWithRule(r.Context(), kind, address, data, q.b.Config.RecognitionRules[kind])
	if err != nil {
		return err
	}
	for i := range v.Candidates {
		for service := range v.Candidates[i].Water {
			if !q.b.Config.Selected(service) {
				delete(v.Candidates[i].Water, service)
			}
		}
	}
	for service := range v.Water {
		if !q.b.Config.Selected(service) {
			delete(v.Water, service)
		}
	}
	w.Header().Set("Content-Type", "application/json")
	return json.NewEncoder(w).Encode(v)
}
func (q billRequest) document(r *http.Request, final bool) (billing.Document, error) {
	if !q.b.Config.Enabled {
		return billing.Document{}, errors.New("формирование выключено")
	}
	if r.PostFormValue("token") != q.token() {
		return billing.Document{}, errors.New("настройки или очередной номер изменились. Обновите страницу")
	}
	v := map[string]billing.Value{}
	for _, svc := range q.b.Config.CalculationRows(q.p) {
		v[svc.ID] = billing.Value{Quantity: r.PostFormValue("qty_" + svc.ID), Amount: r.PostFormValue("amt_" + svc.ID)}
	}
	date := r.PostFormValue("date")
	if parsed, err := time.Parse("02.01.2006", date); err == nil {
		date = parsed.Format(time.DateOnly)
	}
	number := q.b.Next
	if r.PostForm.Has("number") {
		var err error
		number, err = billing.ParseNumber(r.PostFormValue("number"))
		if err != nil {
			return billing.Document{}, err
		}
	}
	return billing.NewDocument(q.b.Config, q.obj.Title(), q.p, date, number, v, final)
}
func (s *Server) billPreview(w http.ResponseWriter, r *http.Request, q billRequest) error {
	d, err := q.document(r, false)
	if err != nil {
		return err
	}
	pages, err := s.views(d, q.b.Signature)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/json")
	return json.NewEncoder(w).Encode(struct {
		Total string
		Pages [2][]template.HTML
	}{d.Total, pages})
}
func (s *Server) billIssue(w http.ResponseWriter, r *http.Request, q billRequest) error {
	if err := r.ParseMultipartForm(4 << 20); err != nil {
		return err
	}
	defer r.MultipartForm.RemoveAll()
	err := s.Store.IssueBilling(q.obj.ID, q.p.String(), func(b store.BillingSettings) (store.BillingPackage, error) {
		q.b = b
		var pack store.BillingPackage
		d, err := q.document(r, true)
		if err != nil {
			return pack, err
		}
		if len(b.Signature) == 0 {
			return pack, errors.New("загрузите общую подпись в конструкторе объекта")
		}
		var files []store.BillingFile
		for i, name := range []string{"Счёт", "Акт"} {
			out, err := billing.Render(d, i == 1, s.Font, b.Signature, true)
			if err != nil {
				return pack, err
			}
			files = append(files, store.BillingFile{Name: name + " №" + d.Number + " от " + d.Date + ".pdf", Data: out.PDF})
		}
		attachments, err := q.attachments(r, d.Date)
		if err != nil {
			return pack, err
		}
		pack.Document = d
		pack.Archive, err = store.PackFiles(append(files, attachments...))
		return pack, err
	})
	if err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
func (q billRequest) attachments(r *http.Request, date string) ([]store.BillingFile, error) {
	var files []store.BillingFile
	rows := q.b.Config.CalculationRows(q.p)
	rows = append(rows, billing.CalculationRow{Service: billing.Service{ID: "receipt"}})
	totalBytes, groups := 0, 0
	advanceHashes := map[[32]byte]bool{}
	advanceNumber := 0
	for _, row := range rows {
		headers := r.MultipartForm.File[row.ID]
		if len(headers) == 0 {
			continue
		}
		groups++
		receipt := row.ID == "receipt"
		if !receipt && row.ID != "power_advance" && len(headers) > 1 {
			return nil, errors.New("для услуги выбран более чем один счёт")
		}
		for i, h := range headers {
			f, err := h.Open()
			if err != nil {
				return nil, err
			}
			data, err := io.ReadAll(io.LimitReader(f, 12<<20+1))
			f.Close()
			if err != nil || len(data) > 12<<20 {
				return nil, errors.New("выберите файлы до 12 МБ каждый, суммарно до 30 МБ")
			}
			if row.ID == "power_advance" {
				hash := sha256.Sum256(data)
				if advanceHashes[hash] {
					continue
				}
				advanceHashes[hash] = true
				advanceNumber++
			}
			totalBytes += len(data)
			if totalBytes > 30<<20 {
				return nil, errors.New("выберите файлы до 12 МБ каждый, суммарно до 30 МБ")
			}
			ext := map[string]string{"application/pdf": ".pdf", "image/png": ".png", "image/jpeg": ".jpg"}[http.DetectContentType(data)]
			if ext == "" || !receipt && ext != ".pdf" {
				return nil, errors.New("счета принимаются в PDF, чеки — в PDF, PNG или JPEG")
			}
			label := strings.TrimPrefix(row.Upload, "Загрузить ")
			if receipt {
				label = fmt.Sprintf("Чек %02d", i+1)
			} else if row.ID == "power_advance" {
				label = fmt.Sprintf("%s %02d", label, advanceNumber)
			}
			name := store.SafeLabel(label) + " — " + store.SafeLabel(q.obj.Title()) + " — " + date + ext
			files = append(files, store.BillingFile{Name: name, Data: data})
		}
	}
	if groups != len(r.MultipartForm.File) {
		return nil, errors.New("неизвестный тип файла")
	}
	return files, nil
}

func (s *Server) billDraftFiles(w http.ResponseWriter, r *http.Request, q billRequest) error {
	if err := r.ParseMultipartForm(4 << 20); err != nil {
		return err
	}
	defer r.MultipartForm.RemoveAll()
	if !q.b.Config.Enabled || r.PostFormValue("token") != q.token() {
		return errors.New("настройки изменились. Обновите страницу")
	}
	files, err := q.attachments(r, q.p.String())
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return errors.New("добавьте файлы для скачивания")
	}
	data, err := store.PackFiles(files)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": "Файлы — " + q.p.String() + ".zip"}))
	_, err = w.Write(data)
	return err
}
func (s *Server) billDownload(w http.ResponseWriter, r *http.Request, q billRequest) error {
	p, err := s.Store.BillingPackage(q.obj.ID, q.p.String())
	if err != nil {
		return err
	}
	raw := r.PathValue("file")
	name := "Комплект №" + p.Document.Number + " — " + p.Document.Date + ".zip"
	typ := "application/zip"
	var reader io.Reader = bytes.NewReader(p.Archive)
	if raw == "attachments" {
		z, err := zipReader(p)
		if err != nil {
			return err
		}
		if len(z.File) <= 2 {
			http.NotFound(w, r)
			return nil
		}
		var buf bytes.Buffer
		out := zip.NewWriter(&buf)
		for _, f := range z.File[2:] {
			if err := out.Copy(f); err != nil {
				return err
			}
		}
		if err := out.Close(); err != nil {
			return err
		}
		reader = &buf
		name = "Файлы — " + q.p.String() + ".zip"
	} else if raw != "all" {
		i, err := strconv.Atoi(raw)
		if err != nil {
			return err
		}
		z, err := zipReader(p)
		if err != nil {
			return err
		}
		if i < 0 || i >= len(z.File) {
			http.NotFound(w, r)
			return nil
		}
		f := z.File[i]
		rc, err := f.Open()
		if err != nil {
			return err
		}
		defer rc.Close()
		reader = rc
		name = f.Name
		typ = mime.TypeByExtension(filepath.Ext(name))
	}
	w.Header().Set("Content-Type", typ)
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	_, err = io.Copy(w, reader)
	return err
}
func (s *Server) billPrint(w http.ResponseWriter, r *http.Request, q billRequest) error {
	p, err := s.Store.BillingPackage(q.obj.ID, q.p.String())
	if err != nil {
		return err
	}
	pages, err := s.views(p.Document, p.Signature)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	return printTemplate.Execute(w, pages)
}

var printTemplate = template.Must(template.New("print").Parse(`<!doctype html><html lang="ru"><meta charset="utf-8"><title>Счёт и акт — печать</title><link rel="stylesheet" href="/assets/billing.css"><body class="bill-print"><button type="button" id="print">Распечатать</button>{{range .}}{{range .}}<article>{{.}}</article>{{end}}{{end}}<script src="/assets/billing-print.js"></script></body></html>`))

func (s *Server) billMail(w http.ResponseWriter, r *http.Request, q billRequest) error {
	p, err := s.Store.BillingPackage(q.obj.ID, q.p.String())
	if err != nil {
		return err
	}
	revision, err := documentRevision(p.Document)
	if err != nil {
		return err
	}
	if revision != r.PostFormValue("revision") {
		return errors.New("Счёт изменился. Откройте письмо заново и проверьте сумму")
	}
	z, err := zipReader(p)
	if err != nil {
		return err
	}
	var files []mailer.Attachment
	for _, f := range z.File {
		rc, err := f.Open()
		if err != nil {
			return err
		}
		data, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			return err
		}
		files = append(files, mailer.Attachment{Name: f.Name, ContentType: mime.TypeByExtension(filepath.Ext(f.Name)), Data: data})
	}
	if err = mailer.SendFiles(s.loadSMTP().config(), r.PostFormValue("to"), r.PostFormValue("subject"), r.PostFormValue("body"), files); err != nil {
		return fmt.Errorf("письмо не отправлено: %w", err)
	}
	if err := s.Store.MarkBillingSent(q.obj.ID, q.p.String(), p); err != nil {
		return fmt.Errorf("письмо отправлено, но статус не сохранён: %w", err)
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func documentRevision(d billing.Document) (string, error) {
	raw, err := json.Marshal(d)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(raw)), nil
}

func (s *Server) billEdit(w http.ResponseWriter, r *http.Request, q billRequest) error {
	pack, err := s.Store.BillingPackage(q.obj.ID, q.p.String())
	if err != nil {
		return err
	}
	revision, err := documentRevision(pack.Document)
	if err != nil {
		return err
	}
	if r.Method == "POST" {
		err = s.Store.ReviseBilling(q.obj.ID, q.p.String(), r.PostFormValue("revision"), func(p store.BillingPackage) (store.BillingPackage, error) {
			d := p.Document
			date, err := time.Parse("02.01.2006", r.PostFormValue("date"))
			if err != nil {
				return p, errors.New("Укажите дату ДД.ММ.ГГГГ")
			}
			d.Date = date.Format("02.01.2006")
			if r.PostForm.Has("number") {
				n, err := billing.ParseNumber(r.PostFormValue("number"))
				if err != nil {
					return p, err
				}
				d.Number = fmt.Sprintf("%05d", n)
			}
			d.Seller = r.PostFormValue("seller")
			d.Bank = r.PostFormValue("bank")
			d.Buyer = r.PostFormValue("buyer")
			d.Basis = r.PostFormValue("basis")
			d.Act = r.PostFormValue("act")
			for _, v := range []string{d.Seller, d.Bank, d.Buyer, d.Basis, d.Act} {
				if len(v) > 20000 {
					return p, errors.New("Слишком длинный текст")
				}
			}
			values := map[string]billing.Value{}
			for _, l := range d.Lines {
				values[l.ID] = billing.Value{Quantity: r.PostFormValue("qty_" + l.ID), Amount: r.PostFormValue("amt_" + l.ID)}
			}
			d, err = billing.Revise(d, values, q.b.Config)
			if err != nil {
				return p, err
			}
			var files []store.BillingFile
			for i, name := range []string{"Счёт", "Акт"} {
				out, err := billing.Render(d, i == 1, s.Font, p.Signature, true)
				if err != nil {
					return p, err
				}
				files = append(files, store.BillingFile{Name: name + " №" + d.Number + " от " + d.Date + ".pdf", Data: out.PDF})
			}
			z, err := zipReader(p)
			if err != nil {
				return p, err
			}
			for _, f := range z.File[2:] {
				stream, err := f.Open()
				if err != nil {
					return p, err
				}
				data, err := io.ReadAll(stream)
				stream.Close()
				if err != nil {
					return p, err
				}
				files = append(files, store.BillingFile{Name: f.Name, Data: data})
			}
			p.Document = d
			p.Archive, err = store.PackFiles(files)
			return p, err
		})
		if err != nil {
			return err
		}
		s.redirect(w, r, q.path())
		return nil
	}
	s.render(w, http.StatusOK, "billing_edit", struct {
		Base
		Doc            billing.Document
		Revision, Path string
	}{
		Base:     s.base("Редактирование счёта и акта", "home"),
		Doc:      pack.Document,
		Revision: revision,
		Path:     q.path(),
	})
	return nil
}

func (s *Server) billDelete(w http.ResponseWriter, r *http.Request, q billRequest) error {
	if err := s.Store.DeleteBilling(q.obj.ID, q.p.String(), r.PostFormValue("revision")); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			http.NotFound(w, r)
			return nil
		}
		return err
	}
	s.redirect(w, r, fmt.Sprintf("/?object=%d&m=%s", q.obj.ID, q.p))
	return nil
}

func readExtractionRule(r *http.Request, id string) billing.ExtractionRule {
	value := func(k string) string { return strings.TrimSpace(r.FormValue("rule_" + id + "_" + k)) }
	return billing.ExtractionRule{Enabled: value("enabled") == "on", Name: value("name"), Match: value("match"), Filter: value("filter"), QuantityColumn: value("quantity"), AmountColumn: value("amount"), Address: value("address") == "on"}
}
func (s *Server) billTestRecognition(w http.ResponseWriter, r *http.Request, q billRequest) error {
	if err := r.ParseMultipartForm(1 << 20); err != nil {
		return err
	}
	defer r.MultipartForm.RemoveAll()
	file, _, err := r.FormFile("sample")
	if err != nil {
		return errors.New("Загрузите образец PDF.")
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, 12<<20+1))
	if err != nil || len(data) > 12<<20 || http.DetectContentType(data) != "application/pdf" {
		return errors.New("Выберите PDF до 12 МБ.")
	}
	text, err := billing.ExtractText(r.Context(), data)
	if err != nil {
		return err
	}
	if r.FormValue("mode") == "text" {
		w.Header().Set("Content-Type", "application/json")
		return json.NewEncoder(w).Encode(struct{ Text string }{text})
	}
	rule := readExtractionRule(r, r.FormValue("kind"))
	rule.Enabled = true
	address := q.obj.Address
	if strings.TrimSpace(address) == "" {
		address = q.obj.Name
	}
	result, err := billing.ApplyExtractionRule(text, address, rule)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/json")
	return json.NewEncoder(w).Encode(struct {
		Text   string
		Result billing.Recognition
	}{text, result})
}
