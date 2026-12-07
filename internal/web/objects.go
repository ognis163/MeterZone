package web

import (
	"errors"
	"fmt"
	"github.com/google/uuid"
	"net/http"
	"strconv"
	"strings"
	"time"

	"indextro/internal/model"
	"indextro/internal/report"
	"indextro/internal/store"
)

type objectListItem struct {
	Object model.Object
	Meters int
	Last   string
	Status report.Status
}

type objectsPageData struct {
	Base
	Items    []objectListItem
	Archived []objectListItem
}

func (s *Server) handleObjects(w http.ResponseWriter, r *http.Request) {
	all, err := s.Store.Objects(true)
	if err != nil {
		s.fail(w, http.StatusInternalServerError, "Ошибка", "Не удалось прочитать объекты.")
		return
	}
	base := s.base("Объекты", "objects")
	base.Flash = s.flash(r)
	s.withObjectContext(w, r, &base, 0, "/")
	data := objectsPageData{Base: base}
	summaries, err := s.Store.ObjectSummaries(model.PeriodOf(time.Now().In(s.Loc)).String())
	if err != nil {
		s.fail(w, 500, "Ошибка", "Не удалось получить статистику объектов.")
		return
	}
	for _, o := range all {
		x := summaries[o.ID]
		item := objectListItem{Object: o, Meters: x.Active, Status: report.Status{Total: x.Active, Filled: x.Filled}}
		if p, err := model.ParsePeriod(x.Last); err == nil {
			item.Last = p.ShortLabel()
		}
		if o.Archived {
			data.Archived = append(data.Archived, item)
		} else {
			data.Items = append(data.Items, item)
		}
	}
	s.render(w, http.StatusOK, "objects", data)
}

type objectDeleteData struct {
	Impact store.DeleteImpact
	Base
	Object    model.Object
	Meters    int
	Readings  int
	FirstText string
	LastText  string
	HasData   bool
}

type objectFormData struct {
	CreateKey string
	Base
	Object            model.Object
	Meters            []model.Meter
	IsNew             bool
	HasData           bool
	Resources         []model.Resource
	ParentOptions     []model.Meter
	ReplacementMeters []model.Meter
	Meter             model.Meter

	// Общие с формой прибора поля разницы дублирующего счётчика.
	RefReading float64
	DupReading float64
	OffsetText string
	OffsetNote string
}

func (s *Server) handleObjectNew(w http.ResponseWriter, r *http.Request) {
	base := s.base("Новый объект", "objects")
	s.withObjectContext(w, r, &base, 0, "/")
	data := objectFormData{
		Base:  base,
		IsNew: true, CreateKey: uuid.NewString(),
		Object: model.Object{
			Kind: model.KindHouse,
		},
	}
	s.render(w, http.StatusOK, "object_form", data)
}

func (s *Server) handleObjectEdit(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(r, "id")
	if !ok {
		s.fail(w, http.StatusNotFound, "Объект не найден", "Некорректный адрес объекта.")
		return
	}
	obj, err := s.Store.Object(id)
	if err != nil {
		s.fail(w, http.StatusNotFound, "Объект не найден", "Возможно, он был удалён.")
		return
	}
	meters, _ := s.Store.Meters(id, true)
	_, _, hasData := s.Store.PeriodRange(id)
	base := s.base("Изменить объект", "objects")
	base.Flash = s.flash(r)
	s.withObjectContext(w, r, &base, obj.ID, "/")
	s.render(w, http.StatusOK, "object_form", objectFormData{
		Base:              base,
		Object:            obj,
		Meters:            meters,
		HasData:           hasData,
		Resources:         model.ResourceOrder,
		ReplacementMeters: meters,
		ParentOptions:     activeParentOptions(meters, 0),
	})
}

func validKind(k string) bool {
	switch k {
	case model.KindHouse, model.KindCommercial, model.KindOther:
		return true
	}
	return false
}

func (s *Server) handleObjectSave(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.fail(w, http.StatusBadRequest, "Ошибка", "Не удалось прочитать форму.")
		return
	}
	id, _ := strconv.ParseInt(r.PostFormValue("id"), 10, 64)
	obj := model.Object{
		ID:            id,
		Name:          strings.TrimSpace(r.PostFormValue("name")),
		Kind:          r.PostFormValue("kind"),
		Address:       strings.TrimSpace(r.PostFormValue("address")),
		Owner:         strings.TrimSpace(r.PostFormValue("owner")),
		AccountWater:  strings.TrimSpace(r.PostFormValue("account_water")),
		AccountEnergy: strings.TrimSpace(r.PostFormValue("account_energy")),
		EmailWater:    strings.TrimSpace(r.PostFormValue("email_water")),
		EmailEnergy:   strings.TrimSpace(r.PostFormValue("email_energy")),
		Note:          strings.TrimSpace(r.PostFormValue("note")),
	}
	if r.PostFormValue("finance_present") != "" {
		obj.FinanceEnabled = r.PostFormValue("finance_enabled") != ""
	} else if id > 0 {
		if old, err := s.Store.Object(id); err == nil {
			obj.FinanceEnabled = old.FinanceEnabled
		}
	}
	if !validKind(obj.Kind) {
		obj.Kind = model.KindHouse
	}
	if r.PostFormValue("archived_present") != "" {
		obj.Archived = r.PostFormValue("archived") != ""
	}
	if obj.Name == "" && obj.Address == "" {
		s.renderObjectError(w, r, obj, "Укажите название или адрес объекта.")
		return
	}
	if len([]rune(obj.Name)) > 120 || len([]rune(obj.Address)) > 300 || len([]rune(obj.Owner)) > 160 {
		s.renderObjectError(w, r, obj, "Слишком длинное название, адрес или собственник.")
		return
	}
	if !validEmail(obj.EmailWater) || !validEmail(obj.EmailEnergy) {
		s.renderObjectError(w, r, obj, "Некорректный адрес почты.")
		return
	}
	key := r.PostFormValue("create_key")
	if id == 0 && key == "" {
		s.fail(w, 400, "Обновите форму", "Для создания объекта откройте новую карточку.")
		return
	}
	if key != "" {
		if _, err := uuid.Parse(key); err != nil {
			s.fail(w, 400, "Ошибка", "Некорректный ключ создания объекта.")
			return
		}
	}
	if err := s.Store.SaveObjectOnce(&obj, key); err != nil {
		s.renderObjectError(w, r, obj, "Не удалось сохранить объект.")
		return
	}
	if r.PostFormValue("after_save") == "meter" {
		s.redirect(w, r, fmt.Sprintf("/meters/new?object=%d&ok=object", obj.ID))
		return
	}
	s.redirect(w, r, fmt.Sprintf("/objects/%d/edit?ok=object", obj.ID))
}

func (s *Server) renderObjectError(w http.ResponseWriter, r *http.Request, obj model.Object, msg string) {
	meters, _ := s.Store.Meters(obj.ID, true)
	base := s.base("Объект", "objects")
	base.Error = msg
	s.withObjectContext(w, r, &base, obj.ID, "/")
	_, _, hasData := s.Store.PeriodRange(obj.ID)
	s.render(w, http.StatusBadRequest, "object_form", objectFormData{
		Base:   base,
		Object: obj,
		Meters: meters,
		IsNew:  obj.ID == 0, CreateKey: r.PostFormValue("create_key"),
		HasData:           hasData,
		Resources:         model.ResourceOrder,
		ReplacementMeters: meters,
		ParentOptions:     activeParentOptions(meters, 0),
	})
}

func (s *Server) handleObjectArchive(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(r, "id")
	if !ok {
		s.fail(w, http.StatusNotFound, "Объект не найден", "Некорректный адрес объекта.")
		return
	}
	if err := s.Store.ArchiveObject(id); err != nil {
		s.fail(w, http.StatusInternalServerError, "Ошибка", "Не удалось архивировать объект.")
		return
	}
	s.redirect(w, r, "/objects?ok=archived")
}

func (s *Server) handleObjectDelete(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(r, "id")
	if !ok {
		s.fail(w, http.StatusNotFound, "Объект не найден", "Некорректный адрес объекта.")
		return
	}
	if r.PostFormValue("confirmed") != "1" {
		s.redirect(w, r, fmt.Sprintf("/objects/%d/delete", id))
		return
	}
	err := s.Store.DeleteObjectReviewed(id, r.PostFormValue("impact"))
	if errors.Is(err, store.ErrImpactChanged) {
		s.renderObjectDelete(w, r, "Состав объекта изменился. Проверьте актуальные данные перед удалением.")
		return
	}
	if err != nil {
		s.fail(w, 500, "Ошибка", "Не удалось удалить объект.")
		return
	}
	s.redirect(w, r, "/objects?ok=deleted")
}

// handleObjectDeleteAsk показывает, чем закончится удаление объекта:
// показания можно сохранить выгрузкой до удаления.
func (s *Server) handleObjectDeleteAsk(w http.ResponseWriter, r *http.Request) {
	s.renderObjectDelete(w, r, "")
}

func (s *Server) renderObjectDelete(w http.ResponseWriter, r *http.Request, msg string) {
	id, ok := parseID(r, "id")
	if !ok {
		s.fail(w, http.StatusNotFound, "Объект не найден", "Некорректный адрес объекта.")
		return
	}
	obj, err := s.Store.Object(id)
	if err != nil {
		s.fail(w, http.StatusNotFound, "Объект не найден", "Возможно, он был удалён.")
		return
	}
	impact, err := s.Store.ObjectImpact(id)
	if err != nil {
		s.fail(w, 500, "Ошибка", "Не удалось проверить состав объекта.")
		return
	}
	first, last, hasData := s.Store.PeriodRange(id)
	base := s.base("Удаление объекта", "objects")
	base.Error = msg
	s.withObjectContext(w, r, &base, obj.ID, "/")
	status := http.StatusOK
	if msg != "" {
		status = http.StatusBadRequest
	}
	s.render(w, status, "object_delete", objectDeleteData{
		Base:      base,
		Object:    obj,
		Impact:    impact,
		Meters:    impact.Meters,
		Readings:  impact.Readings,
		FirstText: first,
		LastText:  last,
		HasData:   hasData,
	})
}

// handleObjectExport отдаёт показания объекта перед удалением: CSV (Excel)
// или PDF за весь период.
func (s *Server) handleObjectExport(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(r, "id")
	if !ok {
		s.fail(w, http.StatusNotFound, "Объект не найден", "Некорректный адрес объекта.")
		return
	}
	obj, err := s.Store.Object(id)
	if err != nil {
		s.fail(w, http.StatusNotFound, "Объект не найден", "Возможно, он был удалён.")
		return
	}
	rows, err := s.Store.ReadingsForObjectExport(id)
	if err != nil || len(rows) == 0 {
		s.renderObjectDelete(w, r, "У объекта нет показаний для выгрузки.")
		return
	}
	if r.URL.Query().Get("format") == "pdf" {
		s.objectReadingsPDF(w, obj, rows)
		return
	}
	s.objectReadingsCSV(w, obj, rows)
}

// ---------------------------------------------------------------- приборы

type meterFormData struct {
	Base
	Meter             model.Meter
	Object            model.Object
	IsNew             bool
	Resources         []model.Resource
	ParentOptions     []model.Meter
	ReplacementMeters []model.Meter
	NextSort          int
	// Показания расчётного и дублирующего, из которых считается разница.
	RefReading float64
	DupReading float64
	OffsetText string
	OffsetNote string
}

// withOffsetReadings заполняет подписи разницы для формы прибора.
func (d *meterFormData) withOffsetReadings() {
	d.OffsetText = model.FormatSigned(d.Meter.Offset)
	switch {
	case !d.Meter.OffsetSet:
		d.OffsetNote = "показания ещё не заданы"
	case d.Meter.Offset > 0:
		d.OffsetNote = "дублирующий больше расчётного"
	case d.Meter.Offset < 0:
		d.OffsetNote = "дублирующий меньше расчётного"
	default:
		d.OffsetNote = "показания совпадают"
	}
}

// renderMeterForm показывает форму прибора, посчитав разницу дублирующего.
func (s *Server) renderMeterForm(w http.ResponseWriter, status int, d meterFormData) {
	d.withOffsetReadings()
	s.render(w, status, "meter_form", d)
}

func (s *Server) handleMeterNew(w http.ResponseWriter, r *http.Request) {
	objectID, err := strconv.ParseInt(r.URL.Query().Get("object"), 10, 64)
	if err != nil || objectID <= 0 {
		s.fail(w, http.StatusNotFound, "Объект не найден", "Некорректный объект.")
		return
	}
	obj, err := s.Store.Object(objectID)
	if err != nil {
		s.fail(w, http.StatusNotFound, "Объект не найден", "Возможно, он был удалён.")
		return
	}
	meters, _ := s.Store.Meters(objectID, true)
	base := s.base("Новый прибор", "objects")
	s.withObjectContext(w, r, &base, obj.ID, "/")
	// Быстрое добавление дублирующего: /meters/new?object=N&parent=M&resource=energy
	preset := model.Meter{ObjectID: obj.ID, Resource: model.WaterCold}
	if v := strings.TrimSpace(r.URL.Query().Get("resource")); model.ValidResource(v) {
		preset.Resource = model.Resource(v)
	}
	if v, err := strconv.ParseInt(strings.TrimSpace(r.URL.Query().Get("parent")), 10, 64); err == nil && v > 0 {
		preset.ParentID = v
		preset.Resource = model.Energy
	}
	s.renderMeterForm(w, http.StatusOK, meterFormData{
		Base:              base,
		Object:            obj,
		Meter:             preset,
		IsNew:             true,
		Resources:         model.ResourceOrder,
		ReplacementMeters: meters,
		ParentOptions:     activeParentOptions(meters, 0),
		NextSort:          len(meters) + 1,
	})
}

func (s *Server) handleMeterEdit(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(r, "id")
	if !ok {
		s.fail(w, http.StatusNotFound, "Прибор не найден", "Некорректный адрес прибора.")
		return
	}
	m, err := s.Store.Meter(id)
	if err != nil {
		s.fail(w, http.StatusNotFound, "Прибор не найден", "Возможно, он был удалён.")
		return
	}
	obj, err := s.Store.Object(m.ObjectID)
	if err != nil {
		s.fail(w, http.StatusNotFound, "Объект не найден", "Возможно, он был удалён.")
		return
	}
	base := s.base("Изменить прибор", "objects")
	s.withObjectContext(w, r, &base, obj.ID, "/")
	meters, _ := s.Store.Meters(m.ObjectID, true)
	s.render(w, http.StatusOK, "meter_form", meterFormData{
		Base:              base,
		Meter:             m,
		Object:            obj,
		Resources:         model.ResourceOrder,
		ReplacementMeters: meters,
		ParentOptions:     activeParentOptions(meters, m.ID),
		// Это правка существующего прибора: показываем блок удаления.
		IsNew: false,
	})
}
func (s *Server) handleMeterSave(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.fail(w, http.StatusBadRequest, "Ошибка", "Не удалось прочитать форму.")
		return
	}
	id, _ := strconv.ParseInt(r.PostFormValue("id"), 10, 64)
	objectID, _ := strconv.ParseInt(r.PostFormValue("object_id"), 10, 64)
	m := model.Meter{
		ID:          id,
		ObjectID:    objectID,
		Resource:    model.Resource(r.PostFormValue("resource")),
		Label:       strings.TrimSpace(r.PostFormValue("label")),
		Brand:       strings.TrimSpace(r.PostFormValue("brand")),
		Serial:      strings.TrimSpace(r.PostFormValue("serial")),
		InstalledOn: strings.TrimSpace(r.PostFormValue("installed_on")),
	}
	if raw := strings.TrimSpace(r.PostFormValue("replaces_id")); raw != "" {
		var err error
		m.ReplacesID, err = strconv.ParseInt(raw, 10, 64)
		if err != nil || m.ReplacesID < 0 {
			s.meterError(w, r, m, "Проверьте выбранный архивный прибор.")
			return
		}
	}
	if !model.ValidResource(string(m.Resource)) {
		s.meterError(w, r, m, "Выберите ресурс.")
		return
	}
	if m.InstalledOn != "" {
		if _, err := parseDate(m.InstalledOn); err != nil {
			s.meterError(w, r, m, "Дата установки должна быть в формате ГГГГ-ММ-ДД.")
			return
		}
	}
	startRaw := strings.TrimSpace(r.PostFormValue("start_value"))
	if startRaw != "" {
		v, err := model.ParseValue(startRaw)
		if err != nil {
			s.meterError(w, r, m, "Начальные показания: "+err.Error())
			return
		}
		m.StartValue = v
	}
	if sortRaw := strings.TrimSpace(r.PostFormValue("sort")); sortRaw != "" {
		if v, err := strconv.Atoi(sortRaw); err == nil {
			m.Sort = v
		}
	}
	meters, _ := s.Store.Meters(objectID, true)
	if raw := strings.TrimSpace(r.PostFormValue("parent_id")); raw != "" && raw != "0" {
		if m.Resource != model.Energy {
			s.meterError(w, r, m, "Дублирующий счётчик возможен только для электроэнергии.")
			return
		}
		parentID, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || parentID <= 0 {
			s.meterError(w, r, m, "Некорректный родительский прибор.")
			return
		}
		var parent *model.Meter
		for i := range meters {
			if meters[i].ID == parentID {
				parent = &meters[i]
				break
			}
		}
		if parent == nil {
			s.meterError(w, r, m, "Родительский прибор не найден.")
			return
		}
		if parent.Archived {
			s.meterError(w, r, m, "Родительский прибор в архиве.")
			return
		}
		if parent.Resource != m.Resource {
			s.meterError(w, r, m, "Дублирующий счётчик должен относиться к тому же ресурсу.")
			return
		}
		if m.ID != 0 && (parentID == m.ID || descendantOf(meters, parentID, m.ID)) {
			s.meterError(w, r, m, "Нельзя выбрать этот же прибор как дублирующий.")
			return
		}
		m.ParentID = parentID
	}

	// Разница дублирующего: вручную со знаком или из двух показаний.
	offsetRaw := strings.TrimSpace(r.PostFormValue("offset_manual"))
	refRaw := strings.TrimSpace(r.PostFormValue("read_ref"))
	dupRaw := strings.TrimSpace(r.PostFormValue("read_dup"))
	switch {
	case m.ParentID != 0 && offsetRaw != "":
		v, errOffset := model.ParseSignedValue(offsetRaw)
		if errOffset != nil {
			s.meterError(w, r, m, "Разница должна быть числом, например +30 или -30.")
			return
		}
		m.Offset = model.Round3(v)
		m.OffsetSet = true
	case m.ParentID != 0 && refRaw != "" && dupRaw != "":
		ref, errRef := model.ParseValue(refRaw)
		dup, errDup := model.ParseValue(dupRaw)
		if errRef != nil || errDup != nil {
			s.meterError(w, r, m, "Показания расчётного и дублирующего должны быть числами.")
			return
		}
		m.Offset = model.Round3(dup - ref)
		m.OffsetSet = true
	case m.ID != 0:
		if old, err := s.Store.Meter(m.ID); err == nil && m.ParentID != 0 {
			m.Offset, m.OffsetSet = old.Offset, old.OffsetSet
		}
	}

	if m.ID != 0 {
		for _, c := range meters {
			if c.ParentID == m.ID && c.Resource != m.Resource {
				s.meterError(w, r, m, "Сначала смените ресурс у дублирующих счётчиков или отвяжите их.")
				return
			}
		}
	}
	if r.PostFormValue("archived_present") != "" {
		m.Archived = r.PostFormValue("archived") != ""
	} else if m.ID != 0 {
		if old, err := s.Store.Meter(m.ID); err == nil {
			m.Archived = old.Archived
		}
	}
	if m.ID != 0 {
		// Смена заводского номера — это замена счётчика: запоминаем прежний
		// номер, чтобы в этом и следующем месяце можно было ввести показания
		// меньше предыдущих.
		if old, err := s.Store.Meter(m.ID); err == nil {
			if !r.PostForm.Has("replaces_id") {
				m.ReplacesID = old.ReplacesID
			}
			m.FinanceMode, m.FinanceEnabled = old.FinanceMode, old.FinanceEnabled
			m.PreviousSerial = old.PreviousSerial
			m.ReplacedAt = old.ReplacedAt
			if m.SerialChanged(old.Serial) {
				history, err := s.Store.ReadingsAfter(m.ID, "")
				if err != nil {
					s.fail(w, 500, "Ошибка", "Не удалось проверить историю прибора.")
					return
				}
				if len(history) > 0 {
					s.meterError(w, r, m, "У прибора есть показания. Для замены снимите его с учёта и создайте новую карточку со ссылкой на архивный прибор.")
					return
				}
			}
			if old.ParentID != m.ParentID {
				history, err := s.Store.ReadingsAfter(m.ID, "")
				if err != nil {
					s.fail(w, 500, "Ошибка", "Не удалось проверить историю.")
					return
				}
				if len(history) > 0 {
					s.meterError(w, r, m, "У прибора есть история. Архивируйте его и создайте новую карточку для другой связи.")
					return
				}
			}
			if m.Serial == "" || strings.EqualFold(strings.TrimSpace(m.Serial), strings.TrimSpace(old.Serial)) {
				m.PreviousSerial = old.PreviousSerial
			}
		}
	}
	if _, err := s.Store.Object(objectID); err != nil {
		s.meterError(w, r, m, "Объект не найден.")
		return
	}
	if err := s.Store.SaveMeter(&m); err != nil {
		msg := "Не удалось сохранить прибор."
		if errors.Is(err, store.ErrMeterReplacement) || errors.Is(err, store.ErrMeterHasSuccessor) {
			msg = err.Error()
		}
		s.meterError(w, r, m, msg)
		return
	}
	s.redirect(w, r, fmt.Sprintf("/objects/%d/edit?ok=meter", objectID))
}

func parseDate(s string) (time.Time, error) {
	return time.Parse("2006-01-02", s)
}

func (s *Server) meterError(w http.ResponseWriter, r *http.Request, m model.Meter, msg string) {
	obj, err := s.Store.Object(m.ObjectID)
	if err != nil {
		s.fail(w, http.StatusBadRequest, "Ошибка", msg)
		return
	}
	base := s.base("Прибор", "objects")
	base.Error = msg
	s.withObjectContext(w, r, &base, obj.ID, "/")
	meters, _ := s.Store.Meters(m.ObjectID, true)
	s.renderMeterForm(w, http.StatusBadRequest, meterFormData{
		Base:              base,
		Meter:             m,
		Object:            obj,
		Resources:         model.ResourceOrder,
		ReplacementMeters: meters,
		ParentOptions:     activeParentOptions(meters, m.ID),
		IsNew:             m.ID == 0,
	})
}

func (s *Server) handleMeterArchive(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(r, "id")
	if !ok {
		s.fail(w, http.StatusNotFound, "Прибор не найден", "Некорректный адрес прибора.")
		return
	}
	m, err := s.Store.Meter(id)
	if err != nil {
		s.fail(w, http.StatusNotFound, "Прибор не найден", "Возможно, он был удалён.")
		return
	}
	active, _ := s.Store.Meters(m.ObjectID, false)
	for _, c := range active {
		if c.ParentID == id {
			s.fail(w, http.StatusBadRequest, "Нельзя в архив",
				"Сначала отвяжите дублирующий счётчик «"+c.Title()+"» или архивируйте его.")
			return
		}
	}
	if err := s.Store.ArchiveMeter(id); err != nil {
		s.fail(w, http.StatusInternalServerError, "Ошибка", "Не удалось архивировать прибор.")
		return
	}
	s.redirect(w, r, fmt.Sprintf("/objects/%d/edit?ok=archived", m.ObjectID))
}

func (s *Server) handleMeterDelete(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(r, "id")
	if !ok {
		s.fail(w, http.StatusNotFound, "Прибор не найден", "Некорректный адрес прибора.")
		return
	}
	m, err := s.Store.Meter(id)
	if err != nil {
		s.fail(w, http.StatusNotFound, "Прибор не найден", "Возможно, он был удалён.")
		return
	}
	if err := s.Store.DeleteMeter(id); err != nil {
		s.fail(w, http.StatusInternalServerError, "Ошибка", "Не удалось удалить прибор.")
		return
	}
	s.redirect(w, r, fmt.Sprintf("/objects/%d/edit?ok=deleted", m.ObjectID))
}
func descendantOf(meters []model.Meter, candidateID, ancestorID int64) bool {
	byID := map[int64]model.Meter{}
	for _, m := range meters {
		byID[m.ID] = m
	}
	cur := candidateID
	for i := 0; i <= len(meters); i++ {
		m, ok := byID[cur]
		if !ok || m.ParentID == 0 {
			return false
		}
		if m.ParentID == ancestorID {
			return true
		}
		cur = m.ParentID
	}
	return true
}

// activeParentOptions — приборы, к которым можно привязать дублирующий
// счётчик: это возможно только для электроэнергии.
func activeParentOptions(meters []model.Meter, excludeID int64) []model.Meter {
	out := make([]model.Meter, 0, len(meters))
	for _, m := range meters {
		if m.ID == excludeID || m.Archived || m.Resource != model.Energy {
			continue
		}
		if excludeID != 0 && descendantOf(meters, m.ID, excludeID) {
			continue
		}
		out = append(out, m)
	}
	return out
}
