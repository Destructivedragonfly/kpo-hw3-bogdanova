package main

import (
	"archive/zip"
	"bytes"
	"testing"

	"vyshbuild/shared"
)

func makeZip(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)

	for name, content := range files {
		f, _ := w.Create(name)
		f.Write([]byte(content))
	}

	w.Close()

	return buf.Bytes()
}

func TestCheck(t *testing.T) {
	tests := []struct {
		name     string
		fileName string
		data     []byte
		want     string
	}{
		{"empty file", "hw.zip", nil, shared.VerdictNotBuilt},
		{"broken zip", "hw.zip", []byte("PK\x03\x04garbage"), shared.VerdictNotBuilt},
		{"only readme", "hw.zip", makeZip(t, map[string]string{"README.md": "# hi"}), shared.VerdictReadmeOnly},
		{"go project", "hw.zip", makeZip(t, map[string]string{"go.mod": "module x", "main.go": "package main\nfunc main() {}\n"}), shared.VerdictBuilt},
		{"go without main", "hw.zip", makeZip(t, map[string]string{"util.go": "package util\n"}), shared.VerdictNotBuilt},
		{"java with pom", "hw.zip", makeZip(t, map[string]string{"pom.xml": "<project/>", "A.java": "class A {}"}), shared.VerdictBuilt},
		{"no code", "hw.zip", makeZip(t, map[string]string{"photo.png": "x", "notes.txt": "y"}), shared.VerdictNotBuilt},
		{"single python file", "hw.py", []byte("if __name__ == '__main__':\n    print(1)\n"), shared.VerdictBuilt},
		{"single readme", "README.md", []byte("# hi"), shared.VerdictReadmeOnly},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Check(tt.fileName, tt.data)

			if got.Verdict != tt.want {
				t.Errorf("verdict = %s (%s), want %s", got.Verdict, got.Details, tt.want)
			}

			if got.Success != (tt.want == shared.VerdictBuilt) {
				t.Errorf("success flag does not match verdict")
			}
		})
	}
}
