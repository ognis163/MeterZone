package web

import (
	"bytes"
	"mime/multipart"
	"net/http/httptest"
	"testing"

	"indextro/internal/billing"
	"indextro/internal/model"
	"indextro/internal/store"
)

func TestAdvanceAttachmentsSkipIdenticalContents(t *testing.T) {
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	for _, file := range []struct{ name, contents string }{
		{"advance.pdf", "%PDF-1.7\nfirst"},
		{"renamed.pdf", "%PDF-1.7\nfirst"},
		{"advance.pdf", "%PDF-1.7\nsecond"},
	} {
		part, err := writer.CreateFormFile("power_advance", file.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = part.Write([]byte(file.contents)); err != nil {
			t.Fatal(err)
		}
	}
	writer.Close()
	req := httptest.NewRequest("POST", "/", &body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	if err := req.ParseMultipartForm(1 << 20); err != nil {
		t.Fatal(err)
	}
	defer req.MultipartForm.RemoveAll()
	q := billRequest{obj: model.Object{Name: "Объект"}, p: model.Period{Year: 2026, Month: 12},
		b: store.BillingSettings{Config: billing.Config{Services: []string{"power"}, PowerWithAdvance: true}}}
	files, err := q.attachments(req, "2026-12-31")
	if err != nil || len(files) != 2 {
		t.Fatalf("files=%d, err=%v", len(files), err)
	}
	if bytes.Equal(files[0].Data, files[1].Data) || files[0].Name == files[1].Name {
		t.Fatal("distinct advances lost")
	}
}
