package main

import (
	"context"
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"mime"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

//go:embed web/*
var embeddedWeb embed.FS

type FileRecord struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Size        int64     `json:"size"`
	ContentType string    `json:"contentType"`
	CreatedAt   time.Time `json:"createdAt"`
	ExpiresAt   time.Time `json:"expiresAt"`
	OneTime     bool      `json:"oneTime"`
	Downloads   int       `json:"downloads"`
}

type Store struct {
	mu      sync.RWMutex
	dir     string
	records map[string]*FileRecord
}

func NewStore(dir string) *Store { return &Store{dir: dir, records: make(map[string]*FileRecord)} }

func (s *Store) Load() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.MkdirAll(filepath.Join(s.dir, "files"), 0755); err != nil {
		return err
	}
	b, err := os.ReadFile(filepath.Join(s.dir, "metadata.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var list []*FileRecord
	if err := json.Unmarshal(b, &list); err != nil {
		return err
	}
	for _, record := range list {
		s.records[record.ID] = record
	}
	return nil
}

func (s *Store) saveLocked() error {
	list := make([]*FileRecord, 0, len(s.records))
	for _, record := range s.records {
		list = append(list, record)
	}
	b, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(s.dir, "metadata.tmp")
	if err := os.WriteFile(tmp, b, 0644); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(s.dir, "metadata.json"))
}

func (s *Store) Add(record *FileRecord, source io.Reader) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tmp := filepath.Join(s.dir, "files", record.ID+".tmp")
	destination := filepath.Join(s.dir, "files", record.ID)
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(f, source)
	closeErr := f.Close()
	if copyErr != nil || closeErr != nil {
		_ = os.Remove(tmp)
		return errors.Join(copyErr, closeErr)
	}
	if err := os.Rename(tmp, destination); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	s.records[record.ID] = record
	if err := s.saveLocked(); err != nil {
		delete(s.records, record.ID)
		_ = os.Remove(destination)
		return err
	}
	return nil
}

func (s *Store) List() []*FileRecord {
	s.mu.RLock()
	defer s.mu.RUnlock()
	now := time.Now()
	list := make([]*FileRecord, 0, len(s.records))
	for _, record := range s.records {
		if record.ExpiresAt.After(now) {
			copyR := *record
			list = append(list, &copyR)
		}
	}
	return list
}

func (s *Store) Get(id string) (*FileRecord, string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	record, ok := s.records[id]
	if !ok || time.Now().After(record.ExpiresAt) {
		return nil, "", os.ErrNotExist
	}
	copyR := *record
	return &copyR, filepath.Join(s.dir, "files", id), nil
}

func (s *Store) Downloaded(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	record, ok := s.records[id]
	if !ok {
		return os.ErrNotExist
	}
	record.Downloads++
	if record.OneTime {
		delete(s.records, id)
		_ = os.Remove(filepath.Join(s.dir, "files", id))
	}
	return s.saveLocked()
}

func (s *Store) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.records[id]; !ok {
		return os.ErrNotExist
	}
	delete(s.records, id)
	_ = os.Remove(filepath.Join(s.dir, "files", id))
	return s.saveLocked()
}

func (s *Store) Cleanup() {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	changed := false
	for id, record := range s.records {
		if now.After(record.ExpiresAt) {
			delete(s.records, id)
			_ = os.Remove(filepath.Join(s.dir, "files", id))
			changed = true
		}
	}
	if changed {
		_ = s.saveLocked()
	}
}

type App struct {
	store     *Store
	maxUpload int64
}

func (a *App) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/files", a.listFiles)
	mux.HandleFunc("POST /api/files", a.uploadFile)
	mux.HandleFunc("DELETE /api/files/{id}", a.deleteFile)
	mux.HandleFunc("GET /d/{id}", a.downloadFile)
	root, err := fs.Sub(embeddedWeb, "web")
	if err != nil {
		panic(err)
	}
	mux.Handle("/", http.FileServer(http.FS(root)))
	return securityHeaders(requestLogger(mux))
}

func (a *App) listFiles(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, a.store.List())
}

func (a *App) uploadFile(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, a.maxUpload+(1<<20))
	if err := r.ParseMultipartForm(a.maxUpload); err != nil {
		writeError(w, http.StatusBadRequest, "file is too large or the form is invalid")
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		writeError(w, http.StatusBadRequest, "select a file to upload")
		return
	}
	defer file.Close()
	if header.Size <= 0 || header.Size > a.maxUpload {
		writeError(w, http.StatusBadRequest, "file size is outside the allowed range")
		return
	}
	expiryHours, err := strconv.Atoi(r.FormValue("expiryHours"))
	if err != nil || (expiryHours != 1 && expiryHours != 24 && expiryHours != 168) {
		writeError(w, http.StatusBadRequest, "expiry must be 1, 24, or 168 hours")
		return
	}
	id, err := randomID(16)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not create a secure link")
		return
	}
	name := filepath.Base(strings.ReplaceAll(header.Filename, "\\", "/"))
	if name == "." || name == "" {
		name = "download"
	}
	contentType := header.Header.Get("Content-Type")
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	record := &FileRecord{ID: id, Name: name, Size: header.Size, ContentType: contentType, CreatedAt: time.Now().UTC(), ExpiresAt: time.Now().UTC().Add(time.Duration(expiryHours) * time.Hour), OneTime: r.FormValue("oneTime") == "true"}
	if err := a.store.Add(record, io.LimitReader(file, a.maxUpload+1)); err != nil {
		log.Printf("save upload: %v", err)
		writeError(w, http.StatusInternalServerError, "could not save the file")
		return
	}
	writeJSON(w, http.StatusCreated, record)
}

func (a *App) downloadFile(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	record, path, err := a.store.Get(id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(path)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", record.ContentType)
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": record.Name}))
	w.Header().Set("Content-Length", strconv.FormatInt(record.Size, 10))
	w.Header().Set("Cache-Control", "private, no-store")
	if _, err := io.Copy(w, f); err == nil {
		_ = a.store.Downloaded(id)
	}
}

func (a *App) deleteFile(w http.ResponseWriter, r *http.Request) {
	if err := a.store.Delete(r.PathValue("id")); errors.Is(err, os.ErrNotExist) {
		writeError(w, http.StatusNotFound, "file not found")
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, "could not delete file")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func randomID(bytes int) (string, error) {
	b := make([]byte, bytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}
func requestLogger(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		next.ServeHTTP(w, r)
		log.Printf("%s %s %s", r.Method, r.URL.Path, time.Since(start).Round(time.Millisecond))
	})
}
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
}

func main() {
	port := getenv("PORT", "8080")
	dataDir := getenv("DATA_DIR", "data")
	maxMB, err := strconv.ParseInt(getenv("MAX_UPLOAD_MB", "100"), 10, 64)
	if err != nil || maxMB < 1 {
		log.Fatal("MAX_UPLOAD_MB must be a positive integer")
	}
	store := NewStore(dataDir)
	if err := store.Load(); err != nil {
		log.Fatalf("load store: %v", err)
	}
	app := &App{store: store, maxUpload: maxMB << 20}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				store.Cleanup()
			case <-ctx.Done():
				return
			}
		}
	}()
	server := &http.Server{Addr: ":" + port, Handler: app.routes(), ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 60 * time.Second}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdownCtx)
	}()
	log.Printf("GoDrop is ready at http://localhost:%s (max upload: %d MB)", port, maxMB)
	if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(fmt.Errorf("server: %w", err))
	}
}
func getenv(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
