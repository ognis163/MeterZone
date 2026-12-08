package web

import (
	"net/http"
	"net/url"
	"testing"
)

func TestResetScopeAndConfirmation(t *testing.T) {
	_, st, h := newTestServer(t)
	count := func(query string) int {
		t.Helper()
		var n int
		if err := st.DB().QueryRow(query).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	exec := func(query string) {
		t.Helper()
		if _, err := st.DB().Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	exec("UPDATE meters SET archived=1 WHERE id=1")
	exec("INSERT INTO billing_signature VALUES(1,X'01')")
	exec("INSERT INTO settings VALUES('smtp','{}')")
	owner := st.Setting("backup_owner", "")
	total := count("SELECT count(*) FROM readings")
	other := count("SELECT count(*) FROM readings JOIN meters ON meters.id=readings.meter_id WHERE object_id=2")
	meters := count("SELECT count(*) FROM meters")
	money := count("SELECT count(*) FROM money")
	for _, path := range []string{"/objects/1/reset-readings", "/settings/reset"} {
		for _, word := range []string{"", "reset", "RESET ", " RESET"} {
			form := url.Values{"confirmation": {word}}
			if rr := request(t, h, "POST", path+"?confirmation=RESET", form, ""); rr.Code != http.StatusBadRequest {
				t.Fatalf("%s accepted %q: %d", path, word, rr.Code)
			}
		}
	}
	if count("SELECT count(*) FROM readings") != total || other == 0 || total <= other {
		t.Fatal("expected readings from both objects")
	}
	form := url.Values{"confirmation": {"RESET"}}
	if rr := request(t, h, "POST", "/objects/1/reset-readings", form, ""); rr.Code != http.StatusSeeOther {
		t.Fatalf("object reset: %d", rr.Code)
	}
	if count("SELECT count(*) FROM readings") != other ||
		count("SELECT count(*) FROM readings JOIN meters ON meters.id=readings.meter_id WHERE object_id=1") != 0 ||
		count("SELECT count(*) FROM meters") != meters || count("SELECT count(*) FROM money") != money {
		t.Fatal("unexpected object reset scope")
	}
	exec("CREATE TRIGGER reject_reset BEFORE DELETE ON objects BEGIN SELECT RAISE(ABORT,'test'); END")
	if rr := request(t, h, "POST", "/settings/reset", form, ""); rr.Code != http.StatusInternalServerError ||
		count("SELECT count(*) FROM readings") != other || count("SELECT count(*) FROM billing_signature") != 1 {
		t.Fatal("failed reset must roll back")
	}
	exec("DROP TRIGGER reject_reset")
	if rr := request(t, h, "POST", "/settings/reset", form, ""); rr.Code != http.StatusSeeOther {
		t.Fatalf("database reset: %d", rr.Code)
	}
	for _, table := range []string{"objects", "meters", "readings", "money", "billing_signature"} {
		if count("SELECT count(*) FROM "+table) != 0 {
			t.Errorf("%s still contains data", table)
		}
	}
	if st.Setting("smtp", "") != "" || st.Setting("backup_owner", "") != owner || st.Setting("skip_startup_seed", "") != "1" {
		t.Fatal("unexpected settings after reset")
	}
}
