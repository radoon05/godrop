package main

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestRandomID(t *testing.T) {
	a, err := randomID(16)
	if err != nil || len(a) != 32 {
		t.Fatalf("randomID = %q, %v", a, err)
	}
	b, _ := randomID(16)
	if a == b {
		t.Fatal("IDs must be unique")
	}
}

func TestUploadListDownload(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "data"))
	if err := store.Load(); err != nil {
		t.Fatal(err)
	}
	app := &App{store: store, maxUpload: 1 << 20}
	server := httptest.NewServer(app.routes())
	defer server.Close()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, _ := writer.CreateFormFile("file", "hello.txt")
	_, _ = part.Write([]byte("hello GoDrop"))
	_ = writer.WriteField("expiryHours", "1")
	_ = writer.WriteField("oneTime", "false")
	_ = writer.Close()
	request, _ := http.NewRequest(http.MethodPost, server.URL+"/api/files", &body)
	request.Header.Set("Content-Type", writer.FormDataContentType())
	response, err := http.DefaultClient.Do(request)
	if err != nil || response.StatusCode != http.StatusCreated {
		t.Fatalf("upload status=%v err=%v", response.StatusCode, err)
	}
	response.Body.Close()
	list := store.List()
	if len(list) != 1 || list[0].Name != "hello.txt" {
		t.Fatalf("unexpected list: %#v", list)
	}
	response, err = http.Get(server.URL + "/d/" + list[0].ID)
	if err != nil || response.StatusCode != http.StatusOK {
		t.Fatalf("download status=%v err=%v", response.StatusCode, err)
	}
	response.Body.Close()
}

func TestRejectLargeUpload(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "data"))
	_ = store.Load()
	app := &App{store: store, maxUpload: 4}
	server := httptest.NewServer(app.routes())
	defer server.Close()
	response, err := http.Post(server.URL+"/api/files", "application/octet-stream", strings.NewReader("too large"))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusCreated {
		t.Fatal("large invalid upload was accepted")
	}
}
