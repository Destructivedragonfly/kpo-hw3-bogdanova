package main

import (
	"archive/zip"
	"bytes"
	"io"
	"path"
	"regexp"
	"strings"

	"vyshbuild/shared"
)

// Правила проверки:
//  1. не пустота
//  2. не только  README/docs
//  3. есть исходный код известного языка
//  4. есть входная точка (main) или build-файл

const maxReadPerFile = 64 << 10 // смотрим только на первые 64 KB каждого файла

// Поясняет, как узнать язык по файлу
type language struct {
	name       string         // "Go"
	extensions []string       // [".go"]
	buildFiles []string       // ["go.mod"]
	entryPoint *regexp.Regexp // как выглядит main
}

var languages = []language{
	{"Go", []string{".go"}, []string{"go.mod"}, regexp.MustCompile(`(?m)^func main\(\)`)},
	{"Python", []string{".py"}, []string{"requirements.txt", "pyproject.toml", "setup.py"}, regexp.MustCompile(`__name__\s*==\s*['"]__main__['"]`)},
	{"Java", []string{".java"}, []string{"pom.xml", "build.gradle"}, regexp.MustCompile(`static\s+void\s+main\s*\(`)},
	{"C#", []string{".cs"}, []string{".csproj", ".sln"}, regexp.MustCompile(`static\s+(void|int|async\s+Task)\s+Main\s*\(`)},
	{"C/C++", []string{".c", ".cpp", ".cc", ".h", ".hpp"}, []string{"Makefile", "CMakeLists.txt"}, regexp.MustCompile(`(?m)\bint\s+main\s*\(`)},
	{"JavaScript", []string{".js", ".ts"}, []string{"package.json"}, nil},
}

var docExtensions = map[string]bool{".md": true, ".txt": true, ".rst": true, ".pdf": true, ".docx": true}

type projectFile struct {
	name    string // путь внутри архива ("src/main.go")
	content []byte // первые <= 64 КБ содержимого
}

// Анализирует файл (.zip архив или один исполняемый файл) и строит отчёт
// Поля сдачи (SubmissionID, Student, AssignmentID, FileID, FileName, SubmittedAt)
// здесь не заполняются - это делает вызывающий код в analyze.
func Check(fileName string, data []byte) shared.Report {
	var checks []shared.Check
	finish := func(verdict, details string) shared.Report {
		return shared.Report{Verdict: verdict, Success: verdict == shared.VerdictBuilt, Details: details, Checks: checks}
	}

	// Правило 1: не пустота
	if len(data) == 0 {
		checks = append(checks, shared.Check{Name: "not_empty", Passed: false, Message: "file is 0 KB"})
		return finish(shared.VerdictNotBuilt, "file is empty")
	}

	checks = append(checks, shared.Check{Name: "not_empty", Passed: true, Message: "file has content"})

	files, err := listFiles(fileName, data)
	if err != nil {
		checks = append(checks, shared.Check{Name: "readable_archive", Passed: false, Message: err.Error()})
		return finish(shared.VerdictNotBuilt, "archive is broken")
	}

	if len(files) == 0 {
		checks = append(checks, shared.Check{Name: "has_files", Passed: false, Message: "archive contains no files"})
		return finish(shared.VerdictNotBuilt, "archive has no files")
	}

	// Правило 2: не только README/docs
	if onlyDocs(files) {
		checks = append(checks, shared.Check{Name: "has_code", Passed: false, Message: "only README / documentation files found"})
		return finish(shared.VerdictReadmeOnly, "only README / docs were submitted")
	}

	// Правило 3: исходный код известного языка
	lang, sources := detectLanguage(files)
	if lang == nil {
		checks = append(checks, shared.Check{Name: "has_code", Passed: false, Message: "no source files of a known language"})
		return finish(shared.VerdictNotBuilt, "no source code found")
	}

	checks = append(checks, shared.Check{Name: "has_code", Passed: true, Message: lang.name + " source files found"})

	// Правило 4: входная точка или build-файл
	buildFile := findBuildFile(files, lang)
	hasMain := lang.entryPoint != nil && hasEntryPoint(sources, lang)

	switch {
	case hasMain:
		checks = append(checks, shared.Check{Name: "has_entry_point", Passed: true, Message: "main function found"})
	case buildFile != "":
		checks = append(checks, shared.Check{Name: "has_entry_point", Passed: true, Message: "build file found: " + buildFile})
	default:
		checks = append(checks, shared.Check{Name: "has_entry_point", Passed: false, Message: "no main function and no build file"})
		return finish(shared.VerdictNotBuilt, "no entry point found")
	}

	return finish(shared.VerdictBuilt, lang.name+" project looks buildable")
}

// Возвращает файлы архива или сам файл, если это не архив изначально
func listFiles(fileName string, data []byte) ([]projectFile, error) {
	isZip := strings.HasSuffix(strings.ToLower(fileName), ".zip") || bytes.HasPrefix(data, []byte("PK\x03\x04"))
	if !isZip {
		return []projectFile{{name: fileName, content: data}}, nil
	}

	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}

	var files []projectFile
	for _, entry := range archive.File {
		if entry.FileInfo().IsDir() || strings.Contains(entry.Name, "__MACOSX/") {
			continue
		}

		f := projectFile{name: entry.Name}
		if rc, err := entry.Open(); err == nil {
			f.content, _ = io.ReadAll(io.LimitReader(rc, maxReadPerFile))
			rc.Close()
		}

		files = append(files, f)
	}

	return files, nil
}

// Проверка, что не все docs
func onlyDocs(files []projectFile) bool {
	// если встречаем хотя бы один не-документ - сразу false.
	for _, f := range files {
		base := strings.ToLower(path.Base(f.name))
		if !docExtensions[path.Ext(base)] && !strings.HasPrefix(base, "readme") && base != "license" {
			return false
		}
	}

	return true
}

// Выбирает язык с максимальным числом файлов.
// Возвращает *language и сами файлы этого языка (чтобы hasEntryPoint искал main только среди них, а не во всех).
func detectLanguage(files []projectFile) (*language, []projectFile) {
	var best *language
	var bestSources []projectFile

	for i := range languages {
		var sources []projectFile
		for _, f := range files {
			if contains(languages[i].extensions, strings.ToLower(path.Ext(f.name))) {
				sources = append(sources, f)
			}
		}

		if len(sources) > len(bestSources) {
			best, bestSources = &languages[i], sources
		}
	}

	return best, bestSources
}

// Проверка, что есть build файл
// Ищет файл, чьё базовое имя совпадает с одним из build-файлов языка.
func findBuildFile(files []projectFile, lang *language) string {
	for _, f := range files {
		base := path.Base(f.name)

		for _, b := range lang.buildFiles {
			if base == b || (strings.HasPrefix(b, ".") && strings.HasSuffix(base, b)) {
				return base
			}
		}
	}

	return ""
}

// Проверка, что есть main
// Идёт по исходникам выбранного языка.
func hasEntryPoint(sources []projectFile, lang *language) bool {
	for _, f := range sources {
		if lang.entryPoint.Match(f.content) {
			return true
		}
	}

	return false
}

// Helper
// Линейный поиск в слайсе.
func contains(list []string, s string) bool {
	for _, item := range list {
		if item == s {
			return true
		}
	}

	return false
}
