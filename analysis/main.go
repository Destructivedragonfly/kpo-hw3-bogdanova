// Сервис File Analysis: проверяет файл на собираемость, сохраняет build report и отдаёт отчёты.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"vyshbuild/shared"
)

var (
	storageURL  = env("STORAGE_URL", "http://localhost:8081") // адрес File Storing Service
	reportsFile = env("REPORTS_FILE", "./data/reports.json")  // файл, куда сохраняются отчёты
	httpClient  = &http.Client{Timeout: 10 * time.Second}     // общий HTTP-клиент с таймаутом 10 секунд

	reportsMu sync.Mutex                   // мьютекс для защиты map от гонок данных
	reports   = map[string]shared.Report{} // in-memory хранилище отчётов, ключ - submission_id, значения - shared.Report
)

func main() {
	loadReports() // восстанавливает отчёты из reportsFile

	// Маршруты
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		shared.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"}) // логирует каждый запрос с префиксом analysis
	})

	mux.HandleFunc("POST /analyze", analyze)
	mux.HandleFunc("GET /reports/{submission_id}", getReport)
	mux.HandleFunc("GET /assignments/{assignment_id}/reports", getAssignmentReports)

	addr := env("ADDR", ":8082")
	log.Printf("analysis listening on %s, storage at %s", addr, storageURL)
	log.Fatal(http.ListenAndServe(addr, shared.LogRequests("analysis", mux)))
}

// Загрузка файла из storage сервиса, проверка, сохранение отчёта
func analyze(w http.ResponseWriter, r *http.Request) {
	var req shared.AnalyzeRequest

	// Проверяем наличие нужных полей
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.SubmissionID == "" || req.FileID == "" {
		shared.WriteError(w, http.StatusBadRequest, "submission_id and file_id are required")
		return
	}

	data, err := downloadFile(req.FileID)
	if err != nil {
		shared.WriteError(w, http.StatusBadGateway, "cannot get file from storage: "+err.Error())
		return
	}

	// Составляем report
	report := Check(req.FileName, data)
	report.SubmissionID = req.SubmissionID
	report.Student = req.Student
	report.AssignmentID = req.AssignmentID
	report.FileID = req.FileID
	report.FileName = req.FileName
	report.SubmittedAt = req.SubmittedAt

	if err := saveReport(report); err != nil {
		shared.WriteError(w, http.StatusInternalServerError, "cannot save report: "+err.Error())
		return
	}

	shared.WriteJSON(w, http.StatusCreated, report)
}

// Синхронный вызов storage
func downloadFile(fileID string) ([]byte, error) {
	resp, err := httpClient.Get(storageURL + "/files/" + fileID)
	if err != nil {
		return nil, fmt.Errorf("service is unavailable")
	}

	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("status %d", resp.StatusCode)
	}

	return io.ReadAll(resp.Body) // файл удобнее иметь в памяти целиком для анализа
}

// HTTP-хендлер для маршрута GET /reports/{submission_id}
// Отдаёт результат проверки конкретной сдачи
func getReport(w http.ResponseWriter, r *http.Request) {
	reportsMu.Lock()
	report, ok := reports[r.PathValue("submission_id")]
	reportsMu.Unlock()

	if !ok {
		shared.WriteError(w, http.StatusNotFound, "report not found")
		return
	}

	shared.WriteJSON(w, http.StatusOK, report)
}

// Сводка для преподавателя по одному заданию
// Под мьютексом перебирает все отчёты, фильтрует по AssignmentID
func getAssignmentReports(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("assignment_id")
	result := shared.AssignmentReports{AssignmentID: id, Reports: []shared.Report{}}

	reportsMu.Lock()

	for _, rep := range reports {
		if rep.AssignmentID != id {
			continue
		}

		result.Reports = append(result.Reports, rep)
		result.Summary.Total++

		switch rep.Verdict {
		case shared.VerdictBuilt:
			result.Summary.Built++
		case shared.VerdictReadmeOnly:
			result.Summary.ReadmeOnly++
		default:
			result.Summary.NotBuilt++
		}
	}

	reportsMu.Unlock()

	sort.Slice(result.Reports, func(i, j int) bool {
		return result.Reports[i].SubmittedAt.Before(result.Reports[j].SubmittedAt)
	})

	shared.WriteJSON(w, http.StatusOK, result)
}

// Восстановление отчётов при старте
func loadReports() {
	data, err := os.ReadFile(reportsFile)
	if os.IsNotExist(err) {
		return
	}

	if err == nil {
		err = json.Unmarshal(data, &reports)
	}

	if err != nil {
		log.Fatal("cannot read reports file: ", err)
	}
}

// Сохранить отчёт
// Тоже под мьютексом
func saveReport(r shared.Report) error {
	reportsMu.Lock()
	defer reportsMu.Unlock()

	reports[r.SubmissionID] = r
	data, err := json.MarshalIndent(reports, "", "  ") // сериализуем всю map с отступами

	if err != nil {
		return err
	}

	os.MkdirAll(filepath.Dir(reportsFile), 0o755) // создаём директорию, если её нет
	return os.WriteFile(reportsFile, data, 0o644)
}

// Helper, чтобы определить, задана ли переменная
func env(key, fallback string) string {
	if val := os.Getenv(key); val != "" {
		return val
	}

	return fallback
}
