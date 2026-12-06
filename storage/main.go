// Сервис File Storage: сохраняет файлы и возвращает их, больше ничего.
package main

import (
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"

	"vyshbuild/shared"
)

const maxUploadSize = 50 << 20                      // 50 MB - лимит на тело запроса
var storageDir = env("STORAGE_DIR", "./data/files") // директория для файлов
// Берётся из переменной окружения STORAGE_DIR, иначе ./data/files.

func main() {
	if err := os.MkdirAll(storageDir, 0o755); err != nil { // создаём директорию хранения
		log.Fatal(err)
	}

	// Регистрация маршрутов
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		shared.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})

	mux.HandleFunc("POST /files", uploadFile)
	mux.HandleFunc("GET /files/{id}", downloadFile)

	address := env("ADDR", ":8081") // если ADDR не задана - берём 8081 как дефолт
	log.Printf("storage listening on %s, saving to %s", address, storageDir)
	log.Fatal(http.ListenAndServe(address, shared.LogRequests("storage", mux)))
}

// Принимает тело HTTP-запроса с полем "file"
// <id> - содержимое, <id>.name - оригинальное имя файла.
func uploadFile(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxUploadSize) // ограничивает тело запроса

	file, header, err := r.FormFile("file") // проверяем, что поле "file" есть
	if err != nil {
		shared.WriteError(w, http.StatusBadRequest, "field 'file' is required")
		return
	}

	defer file.Close()

	id := shared.NewID()                                 // создаём уникальный id файла
	out, err := os.Create(filepath.Join(storageDir, id)) // склеивает путь и создаёт указатель на открытый файл, куда пишем
	if err != nil {
		shared.WriteError(w, http.StatusInternalServerError, "cannot save file: "+err.Error())
		return
	}

	defer out.Close()

	size, err := io.Copy(out, file) // потоковое копирование тела в файл
	if err == nil {
		err = os.WriteFile(filepath.Join(storageDir, id+".name"), []byte(header.Filename), 0o644)
	}

	if err != nil {
		shared.WriteError(w, http.StatusInternalServerError, "cannot save file: "+err.Error())
		return
	}

	// Пишем JSON в HTTP-ответ клиенту
	shared.WriteJSON(w, http.StatusCreated, shared.StoredFile{ID: id, Name: header.Filename, Size: size})
}

// Скачивание файла
func downloadFile(w http.ResponseWriter, r *http.Request) {
	id := filepath.Base(r.PathValue("id")) // отбрасывает всё, кроме последнего компонента пути - защита от path traversal
	file, err := os.Open(filepath.Join(storageDir, id))

	if err != nil {
		shared.WriteError(w, http.StatusNotFound, "file not found")
		return
	}

	defer file.Close()

	name, _ := os.ReadFile(filepath.Join(storageDir, id+".name"))

	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", `attachment; filename="`+string(name)+`"`)

	io.Copy(w, file) // снова отдаём потоком, без загрузки в память
}

// Helper, чтобы определить, задана ли STORAGE_DIR
func env(key, fallback string) string {
	if val := os.Getenv(key); val != "" {
		return val
	}

	return fallback
}
