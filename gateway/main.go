// API Gateway: единая точка входа для клиентов и оркестратор сценария сдачи
// Синхронно вызывает бизнес-сервисы в правильном порядке,
// склеивает результаты и переводит любые сбои в понятный клиенту ответ
package main

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime/multipart"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"vyshbuild/shared"
)

const maxUploadSize = 50 << 20 // 50 MB максимум

//go:embed index.html
var indexPage []byte

// Маленькая структура для ошибок
type service struct {
	name string // имя в тексте ошибки
	url  string // адрес
}

var (
	storage  = service{"storage", env("STORAGE_URL", "http://localhost:8081")} // адреса из env
	analysis = service{"analysis", env("ANALYSIS_URL", "http://localhost:8082")}

	httpClient = &http.Client{Timeout: 10 * time.Second} // общий HTTP-клиент с таймаутом 10 секунд
)

// Ошибка с уже готовым HTTP-статусом
type serviceError struct {
	status  int
	message string
}

func (e *serviceError) Error() string { return e.message }

func main() {
	// Маршруты
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(indexPage)
	})

	mux.HandleFunc("GET /health", health)
	mux.HandleFunc("POST /submissions", createSubmission)
	mux.HandleFunc("GET /submissions/{id}/report", func(w http.ResponseWriter, r *http.Request) {
		passThroughJSON(w, analysis, "/reports/"+r.PathValue("id"))
	})

	mux.HandleFunc("GET /assignments/{id}/reports", func(w http.ResponseWriter, r *http.Request) {
		passThroughJSON(w, analysis, "/assignments/"+r.PathValue("id")+"/reports")
	})

	mux.HandleFunc("GET /files/{id}", downloadFile)

	addr := env("ADDR", ":8080") // если ADDR не задана - берём 8080 как дефолт
	log.Printf("gateway listening on %s", addr)
	log.Fatal(http.ListenAndServe(addr, shared.LogRequests("gateway", mux)))
}

// Последовательно (один за другим, не параллельно)
// отправляет HTTP-запрос GET /health каждому из двух сервисов - storage и analysis, возвращает JSON с результатами
func health(w http.ResponseWriter, r *http.Request) {
	result := map[string]string{"gateway": "ok", "storage": "ok", "analysis": "ok"}
	code := http.StatusOK

	for _, s := range []service{storage, analysis} {
		if _, _, err := s.call("GET", "/health", "", nil); err != nil {
			result[s.name], code = "down", http.StatusServiceUnavailable
		}
	}

	shared.WriteJSON(w, code, result)
}

// Главный сценарий: сохранить -> проанализировать -> ответить клиенту
func createSubmission(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxUploadSize)
	student := strings.TrimSpace(r.FormValue("student"))
	assignmentID := strings.TrimSpace(r.FormValue("assignment_id"))
	file, header, err := r.FormFile("file")

	if student == "" || assignmentID == "" || err != nil {
		shared.WriteError(w, http.StatusBadRequest, "fields 'student', 'assignment_id' and 'file' are required (multipart/form-data)")
		return
	}

	defer file.Close()

	submissionID := shared.NewID()

	// Cохраняем файл (в storage)
	var form bytes.Buffer
	formWriter := multipart.NewWriter(&form)
	part, _ := formWriter.CreateFormFile("file", header.Filename)
	io.Copy(part, file)
	formWriter.Close()

	data, _, err := storage.call("POST", "/files", formWriter.FormDataContentType(), &form)
	if err != nil {
		writeError(w, err, "submission was not saved", nil)
		return
	}

	var saved shared.StoredFile
	json.Unmarshal(data, &saved)

	// Анализируем файл
	payload, _ := json.Marshal(shared.AnalyzeRequest{
		SubmissionID: submissionID,
		Student:      student,
		AssignmentID: assignmentID,
		FileID:       saved.ID,
		FileName:     saved.Name,
		SubmittedAt:  time.Now().UTC(),
	})

	data, _, err = analysis.call("POST", "/analyze", "application/json", bytes.NewReader(payload))
	if err != nil {
		writeError(w, err, "file was saved, but not analyzed", map[string]any{"submission_id": submissionID, "file_id": saved.ID})
		return
	}

	var report shared.Report
	json.Unmarshal(data, &report)

	// Ответ клиенту
	shared.WriteJSON(w, http.StatusCreated, shared.SubmissionResult{SubmissionID: submissionID, FileID: saved.ID, Report: report})
}

// Связь клиента со storage через gateway, загрузка файла
func downloadFile(w http.ResponseWriter, r *http.Request) {
	data, header, err := storage.call("GET", "/files/"+r.PathValue("id"), "", nil)

	if err != nil {
		writeError(w, err, "file not found", nil)
		return
	}

	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", header.Get("Content-Disposition"))

	w.Write(data)
}

// Берёт JSON у другого сервиса и отдаёт его клиенту как есть
func passThroughJSON(w http.ResponseWriter, s service, path string) {
	data, _, err := s.call("GET", path, "", nil)
	if err != nil {
		writeError(w, err, "not found", nil)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.Write(data)
}

// Единая точка вызова вниз, к сервису
// Сборка запроса и сквозная обработка ошибок.
func (s service) call(method, path, contentType string, body io.Reader) ([]byte, http.Header, error) {
	req, err := http.NewRequest(method, s.url+path, body)
	if err != nil {
		return nil, nil, &serviceError{http.StatusInternalServerError, err.Error()}
	}

	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		var netErr net.Error
		if errors.As(err, &netErr) && netErr.Timeout() {
			return nil, nil, &serviceError{http.StatusGatewayTimeout, s.name + " service did not answer in time"}
		}

		return nil, nil, &serviceError{http.StatusServiceUnavailable, s.name + " service is unavailable, try again later"}
	}

	defer resp.Body.Close()

	data, _ := io.ReadAll(resp.Body)

	// Классификация HTTP-статусов ответа
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return nil, nil, &serviceError{http.StatusNotFound, "not found"}
	case resp.StatusCode >= 400:
		msg := fmt.Sprintf("%s service returned an error (%d): %s", s.name, resp.StatusCode, bytes.TrimSpace(data))
		return nil, nil, &serviceError{http.StatusBadGateway, msg}
	}

	return data, resp.Header, nil
}

// Формирование понятного JSON-ответа
func writeError(w http.ResponseWriter, err error, context string, extra map[string]any) {
	status, message := http.StatusInternalServerError, err.Error()
	if se, ok := err.(*serviceError); ok {
		status = se.status
	}

	body := map[string]any{"error": message}
	if status == http.StatusNotFound {
		body["error"] = context
	} else {
		body["details"] = context
	}

	// дополнительные поля добавляются в тело поверх
	for k, v := range extra {
		body[k] = v
	}

	shared.WriteJSON(w, status, body)
}

// Helper, чтобы определить, задана ли переменная
func env(key, fallback string) string {
	if val := os.Getenv(key); val != "" {
		return val
	}

	return fallback
}
