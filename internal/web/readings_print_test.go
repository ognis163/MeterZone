package web

import (
	"net/http"
	"strings"
	"testing"

	"indextro/internal/model"
)

func TestSubmittedReadingsPrint(t *testing.T) {
	_, st, h := newTestServer(t)
	obj := model.Object{Name: "Печатный объект"}
	if err := st.SaveObject(&obj); err != nil {
		t.Fatal(err)
	}
	for _, resource := range []model.Resource{model.WaterCold, model.WaterHot, model.Energy} {
		m := model.Meter{ObjectID: obj.ID, Resource: resource, Serial: string(resource) + "-123"}
		if err := st.SaveMeter(&m); err != nil {
			t.Fatal(err)
		}
		for period, value := range map[string]float64{"2025-12": 100, "2026-01": 110, "2026-03": 125} {
			if err := st.SaveReading(m.ID, period, value, ""); err != nil {
				t.Fatal(err)
			}
		}
	}
	journal := request(t, h, http.MethodGet, "/journal?object="+itoa(obj.ID)+"&from=2026-03&to=2026-03&scope=energy", nil, "").Body.String()
	for _, want := range []string{"Электро <b>125</b>", "(15 кВт·ч)", "Помещение", "Печать таблицы", "Весь журнал CSV"} {
		if !strings.Contains(journal, want) {
			t.Fatalf("journal missing %q", want)
		}
	}
	full := request(t, h, http.MethodGet, "/o/"+itoa(obj.ID)+"/journal.csv", nil, "").Body.String()
	for _, want := range []string{"2025-12;Показания;", "2026-03;Показания;Электро;Помещение;energy-123;110;125;15;кВт·ч", "ХВС;Помещение"} {
		if !strings.Contains(full, want) {
			t.Fatalf("full journal missing %q", want)
		}
	}
	target := "/journal/print?object=" + itoa(obj.ID) + "&from=2026-01&to=2026-03&scope=water"
	rr := request(t, h, http.MethodGet, target, nil, "")
	body := rr.Body.String()
	for _, want := range []string{"Холодная вода", "Горячая вода", "Месяц и год", "Предыдущее", "Переданное", "Январь 2026", "Март 2026", ">100<", ">110<", ">125<", ">25<", "</html>"} {
		if rr.Code != 200 || !strings.Contains(body, want) {
			t.Fatalf("print missing %q, code %d", want, rr.Code)
		}
	}
	if strings.Count(body, `class="readings-print-table"`) != 1 || strings.Contains(body, "Февраль 2026") || strings.Contains(body, "Электроэнергия") {
		t.Fatal("wrong water table or invented readings")
	}
	rr = request(t, h, http.MethodGet, strings.Replace(target, "scope=water", "scope=energy", 1), nil, "")
	if !strings.Contains(rr.Body.String(), "Электроэнергия") || strings.Contains(rr.Body.String(), "Горячая вода") {
		t.Fatal("wrong energy scope")
	}
	rr = request(t, h, http.MethodGet, strings.Replace(target, "from=2026-01", "from=2026-04", 1), nil, "")
	if rr.Code != 400 {
		t.Fatal("reversed range accepted")
	}
}
