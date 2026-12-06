// Единый контракт обмена между сервисами и несколько переиспользуемых функций
package shared

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"log"
	"net/http"
	"time"
)

// Вердикты - строковые константы
const (
	VerdictBuilt      = "built"       // зелёный build
	VerdictNotBuilt   = "not_built"   // красный build
	VerdictReadmeOnly = "readme_only" // только docs
)

// StoredFile - ответ storage после сохранения файла
type StoredFile struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Size int64  `json:"size"`
}

// AnalyzeRequest - запрос gateway к analysis
type AnalyzeRequest struct {
	SubmissionID string    `json:"submission_id"`
	Student      string    `json:"student"`
	AssignmentID string    `json:"assignment_id"`
	FileID       string    `json:"file_id"`
	FileName     string    `json:"file_name"`
	SubmittedAt  time.Time `json:"submitted_at"`
}

// Check - одна проверка собираемости
type Check struct {
	Name    string `json:"name"`
	Passed  bool   `json:"passed"`
	Message string `json:"message"`
}

// Report - главный тип ответа на check собираемости
// Report хранит и вердикт и метаданные, чтобы analysis смог построить сводку.
type Report struct {
	SubmissionID string    `json:"submission_id"`
	Student      string    `json:"student"`
	AssignmentID string    `json:"assignment_id"`
	FileID       string    `json:"file_id"`
	FileName     string    `json:"file_name"`
	SubmittedAt  time.Time `json:"submitted_at"`

	Verdict string  `json:"verdict"` // built / not_built / readme_only
	Success bool    `json:"success"` // true только для "built"
	Details string  `json:"details"` // объяснение в одну строку
	Checks  []Check `json:"checks"`
}

// Summary - счётчики для сводки
type Summary struct {
	Total      int `json:"total"`
	Built      int `json:"built"`
	NotBuilt   int `json:"not_built"`
	ReadmeOnly int `json:"readme_only"`
}

// AssignmentReports - ответ сводки GET /assignments/{id}/reports
type AssignmentReports struct {
	AssignmentID string   `json:"assignment_id"`
	Summary      Summary  `json:"summary"`
	Reports      []Report `json:"reports"`
}

// SubmissionResult - ответ на сдачу POST /submissions.
type SubmissionResult struct {
	SubmissionID string `json:"submission_id"`
	FileID       string `json:"file_id"`
	Report       Report `json:"report"`
}

// WriteJSON - единая запись JSON
func WriteJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

// WriteError - единая запись ошибки
func WriteError(w http.ResponseWriter, status int, message string) {
	WriteJSON(w, status, map[string]string{"error": message})
}

// NewID - генерация идентификатора
// Возвращает случайную 16-символьную hex-строку.
func NewID() string {
	b := make([]byte, 8)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// Оборачивает хендлер (next) и логирует каждый запрос
func LogRequests(service string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		next.ServeHTTP(w, r)
		log.Printf("[%s] %s %s (%s)", service, r.Method, r.URL.Path, time.Since(start).Round(time.Millisecond))
	})
}
