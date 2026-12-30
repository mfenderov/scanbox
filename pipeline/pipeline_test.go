package pipeline

import (
	"bytes"
	"context"
	"errors"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/types"
)

func fixture(t *testing.T, name string) string {
	t.Helper()
	path := filepath.Join("testdata", name)
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("fixture %s: %v", path, err)
	}
	return path
}

func samplePages(t *testing.T) []string {
	t.Helper()
	return []string{fixture(t, "page1.jpg"), fixture(t, "page2.jpg")}
}

func fileNames(paths []string) []string {
	names := make([]string, len(paths))
	for index, path := range paths {
		names[index] = filepath.Base(path)
	}
	return names
}

func requireNames(t *testing.T, paths []string, want ...string) {
	t.Helper()
	if got := fileNames(paths); !slices.Equal(got, want) {
		t.Fatalf("file names = %v, want %v", got, want)
	}
}

func requireDirNames(t *testing.T, dir string, want ...string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir(%s): %v", dir, err)
	}
	got := make([]string, len(entries))
	for index, entry := range entries {
		got[index] = entry.Name()
	}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("directory %s contains %v, want %v", dir, got, want)
	}
}

func pdfPageCount(t *testing.T, path string) int {
	t.Helper()
	count, err := api.PageCountFile(context.Background(), path)
	if err != nil {
		t.Fatalf("PageCountFile(%s): %v", path, err)
	}
	return count
}

func pdfPageDims(t *testing.T, path string) []types.Dim {
	t.Helper()
	dims, err := api.PageDimsFile(context.Background(), path)
	if err != nil {
		t.Fatalf("PageDimsFile(%s): %v", path, err)
	}
	return dims
}

func extractText(t *testing.T, pdfPath string, options ...string) string {
	t.Helper()
	args := append(append([]string{}, options...), pdfPath, "-")
	cmd := exec.Command("pdftotext", args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	output, err := cmd.Output()
	if err != nil {
		t.Fatalf("pdftotext %s: %v (stderr: %s)", pdfPath, err, stderr.String())
	}
	return strings.ToLower(string(output))
}

func checkPipelineError(err error, substring string) error {
	if err == nil {
		return errors.New("expected an error")
	}
	var pipelineErr *PipelineError
	if !errors.As(err, &pipelineErr) {
		return errors.New("error type is not *PipelineError")
	}
	if !strings.Contains(err.Error(), substring) {
		return errors.New("error message " + err.Error() + " does not contain " + substring)
	}
	return nil
}

func requirePipelineError(t *testing.T, err error, substring string) {
	t.Helper()
	if checkErr := checkPipelineError(err, substring); checkErr != nil {
		t.Fatalf("%v (error: %v)", checkErr, err)
	}
}

func requirePDFPageSize(t *testing.T, dim types.Dim, wantWidth, wantHeight float64) {
	t.Helper()
	if math.Abs(dim.Width-wantWidth) > 1 {
		t.Fatalf("page width = %f, want %f", dim.Width, wantWidth)
	}
	if math.Abs(dim.Height-wantHeight) > 1 {
		t.Fatalf("page height = %f, want %f", dim.Height, wantHeight)
	}
}

func TestPDFWithoutOCRCombinesPagesWithExpectedSize(t *testing.T) {
	outDir := t.TempDir()
	created, err := SavePages(samplePages(t), OutputOptions{
		Stem:    "Scan_2026-12-28_1500",
		Folder:  outDir,
		OCR:     false,
		Combine: true,
	})
	if err != nil {
		t.Fatalf("SavePages: %v", err)
	}
	wantPath := filepath.Join(outDir, "Scan_2026-12-28_1500.pdf")
	if !slices.Equal(created, []string{wantPath}) {
		t.Fatalf("created = %v, want [%s]", created, wantPath)
	}
	info, err := os.Stat(wantPath)
	if err != nil || info.Size() == 0 {
		t.Fatalf("output stat = %v, %v; want non-empty file", info, err)
	}
	if count := pdfPageCount(t, wantPath); count != 2 {
		t.Fatalf("page count = %d, want 2", count)
	}
	wantWidth := (1240.0 / 300.0) * 72.0
	wantHeight := (520.0 / 300.0) * 72.0
	dims := pdfPageDims(t, wantPath)
	if len(dims) != 2 {
		t.Fatalf("page dimensions count = %d, want 2", len(dims))
	}
	for _, dim := range dims {
		requirePDFPageSize(t, dim, wantWidth, wantHeight)
	}
	data, err := os.ReadFile(wantPath)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	for _, entry := range []string{
		"/Title (Scan_2026-12-28_1500)",
		"/Creator (Scanbox)",
		"/Producer (Scanbox)",
	} {
		if !bytes.Contains(data, []byte(entry)) {
			t.Fatalf("PDF is missing metadata entry %s", entry)
		}
	}
	requireDirNames(t, outDir, "Scan_2026-12-28_1500.pdf")
}

func TestPDFWithOCREmbedsSearchableText(t *testing.T) {
	outDir := t.TempDir()
	created, err := SavePages(samplePages(t), OutputOptions{
		Stem:    "Scan_ocr",
		Folder:  outDir,
		OCR:     true,
		Combine: true,
	})
	if err != nil {
		t.Fatalf("SavePages: %v", err)
	}
	requireNames(t, created, "Scan_ocr.pdf")
	if count := pdfPageCount(t, created[0]); count != 2 {
		t.Fatalf("page count = %d, want 2", count)
	}
	text := extractText(t, created[0])
	for _, needle := range []string{"scanbox", "invoice", "2026", "erlangen"} {
		if !strings.Contains(text, needle) {
			t.Fatalf("missing %q in extracted text: %q", needle, text)
		}
	}
	secondPage := extractText(t, created[0], "-f", "2", "-l", "2")
	for _, needle := range []string{"scanbox", "page 2"} {
		if !strings.Contains(secondPage, needle) {
			t.Fatalf("missing %q in page 2 text: %q", needle, secondPage)
		}
	}
	requireDirNames(t, outDir, "Scan_ocr.pdf")
}

func TestCombineFalseWritesOnePDFPerPage(t *testing.T) {
	outDir := t.TempDir()
	options := OutputOptions{Stem: "Split", Folder: outDir, OCR: false, Combine: false}
	first, err := SavePages(samplePages(t), options)
	if err != nil {
		t.Fatalf("first SavePages: %v", err)
	}
	wantFirst := []string{
		filepath.Join(outDir, "Split_001.pdf"),
		filepath.Join(outDir, "Split_002.pdf"),
	}
	if !slices.Equal(first, wantFirst) {
		t.Fatalf("first = %v, want %v", first, wantFirst)
	}
	for _, path := range first {
		if count := pdfPageCount(t, path); count != 1 {
			t.Fatalf("%s page count = %d, want 1", path, count)
		}
	}
	second, err := SavePages(samplePages(t), options)
	if err != nil {
		t.Fatalf("second SavePages: %v", err)
	}
	requireNames(t, second, "Split-1_001.pdf", "Split-1_002.pdf")
	requireDirNames(t, outDir, "Split_001.pdf", "Split_002.pdf", "Split-1_001.pdf", "Split-1_002.pdf")
}

func TestCombineFalseWithOCRAddsTextPerPage(t *testing.T) {
	outDir := t.TempDir()
	created, err := SavePages(samplePages(t), OutputOptions{
		Stem:         "SplitOcr",
		Folder:       outDir,
		OCR:          true,
		OCRLanguages: "deu+eng",
		Combine:      false,
	})
	if err != nil {
		t.Fatalf("SavePages: %v", err)
	}
	requireNames(t, created, "SplitOcr_001.pdf", "SplitOcr_002.pdf")
	for _, path := range created {
		if count := pdfPageCount(t, path); count != 1 {
			t.Fatalf("%s page count = %d, want 1", path, count)
		}
		if text := extractText(t, path); !strings.Contains(text, "scanbox") {
			t.Fatalf("%s missing scanbox in text: %q", path, text)
		}
	}
}

func TestCombinedPDFCollisionsKeepOriginalBytes(t *testing.T) {
	outDir := t.TempDir()
	options := OutputOptions{Stem: "Collide", Folder: outDir, OCR: false, Combine: true}
	first, err := SavePages(samplePages(t), options)
	if err != nil {
		t.Fatalf("first SavePages: %v", err)
	}
	original, err := os.ReadFile(first[0])
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	second, err := SavePages(samplePages(t), options)
	if err != nil {
		t.Fatalf("second SavePages: %v", err)
	}
	third, err := SavePages(samplePages(t), options)
	if err != nil {
		t.Fatalf("third SavePages: %v", err)
	}
	requireNames(t, first, "Collide.pdf")
	requireNames(t, second, "Collide-1.pdf")
	requireNames(t, third, "Collide-2.pdf")
	after, err := os.ReadFile(first[0])
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if !bytes.Equal(after, original) {
		t.Fatal("original PDF bytes changed after collision saves")
	}
	requireDirNames(t, outDir, "Collide.pdf", "Collide-1.pdf", "Collide-2.pdf")
}

func TestOverwriteReplacesCombinedPDF(t *testing.T) {
	outDir := t.TempDir()
	options := OutputOptions{
		Stem:      "Over",
		Folder:    outDir,
		OCR:       false,
		Overwrite: true,
		Combine:   true,
	}
	wantPath := filepath.Join(outDir, "Over.pdf")
	first, err := SavePages([]string{fixture(t, "page1.jpg")}, options)
	if err != nil {
		t.Fatalf("first SavePages: %v", err)
	}
	if !slices.Equal(first, []string{wantPath}) {
		t.Fatalf("first = %v, want [%s]", first, wantPath)
	}
	if count := pdfPageCount(t, wantPath); count != 1 {
		t.Fatalf("page count = %d, want 1", count)
	}
	second, err := SavePages(samplePages(t), options)
	if err != nil {
		t.Fatalf("second SavePages: %v", err)
	}
	if !slices.Equal(second, []string{wantPath}) {
		t.Fatalf("second = %v, want [%s]", second, wantPath)
	}
	if count := pdfPageCount(t, wantPath); count != 2 {
		t.Fatalf("page count = %d, want 2", count)
	}
	requireDirNames(t, outDir, "Over.pdf")
}

func TestOverwriteIsRejectedUnlessCombinedPDF(t *testing.T) {
	outDir := t.TempDir()
	cases := []struct {
		name    string
		options OutputOptions
	}{
		{
			name: "combine false",
			options: OutputOptions{
				Stem: "BadOverwrite", Folder: outDir, OCR: false, Overwrite: true, Combine: false,
			},
		},
		{
			name: "jpg format",
			options: OutputOptions{
				Stem: "BadOverwrite", Folder: outDir, Fmt: "jpg", OCR: false, Overwrite: true, Combine: true,
			},
		},
	}
	for _, tc := range cases {
		_, err := SavePages(samplePages(t), tc.options)
		if checkErr := checkPipelineError(err, "overwrite requires combined PDF output"); checkErr != nil {
			t.Fatalf("%s: %v (error: %v)", tc.name, checkErr, err)
		}
	}
	requireDirNames(t, outDir)
}

func TestJPGOutputCopiesBytesAndAvoidsCollisions(t *testing.T) {
	outDir := t.TempDir()
	pages := samplePages(t)
	options := OutputOptions{
		Stem:   "Export",
		Folder: outDir,
		Fmt:    "jpg",
		OCR:    true,
	}
	first, err := SavePages(pages, options)
	if err != nil {
		t.Fatalf("first SavePages: %v", err)
	}
	wantFirst := []string{
		filepath.Join(outDir, "Export_001.jpg"),
		filepath.Join(outDir, "Export_002.jpg"),
	}
	if !slices.Equal(first, wantFirst) {
		t.Fatalf("first = %v, want %v", first, wantFirst)
	}
	for index, path := range first {
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("ReadFile(%s): %v", path, err)
		}
		want, err := os.ReadFile(pages[index])
		if err != nil {
			t.Fatalf("ReadFile(%s): %v", pages[index], err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("%s bytes differ from %s", path, pages[index])
		}
	}
	second, err := SavePages(pages, options)
	if err != nil {
		t.Fatalf("second SavePages: %v", err)
	}
	requireNames(t, second, "Export-1_001.jpg", "Export-1_002.jpg")
	requireDirNames(t, outDir, "Export_001.jpg", "Export_002.jpg", "Export-1_001.jpg", "Export-1_002.jpg")
}

func TestInvalidRequestsReturnPipelineErrors(t *testing.T) {
	outDir := t.TempDir()
	pages := samplePages(t)
	cases := []struct {
		name    string
		pages   []string
		options OutputOptions
		message string
	}{
		{
			name:    "empty pages",
			pages:   nil,
			options: OutputOptions{Stem: "Empty", Folder: outDir, Combine: true},
			message: "No page images to save",
		},
		{
			name:    "missing input",
			pages:   []string{filepath.Join(outDir, "missing.jpg")},
			options: OutputOptions{Stem: "Missing", Folder: outDir, Combine: true},
			message: "Page image not found",
		},
		{
			name:    "missing folder",
			pages:   pages,
			options: OutputOptions{Stem: "NoFolder", Folder: filepath.Join(outDir, "nope"), Combine: true},
			message: "Target folder does not exist",
		},
		{
			name:    "bad format",
			pages:   pages,
			options: OutputOptions{Stem: "BadFmt", Folder: outDir, Fmt: "png", Combine: true},
			message: "Unsupported output format",
		},
		{
			name:    "negative dpi",
			pages:   pages,
			options: OutputOptions{Stem: "BadDpi", Folder: outDir, DPI: -1, Combine: true},
			message: "dpi must be a positive number",
		},
	}
	for _, tc := range cases {
		_, err := SavePages(tc.pages, tc.options)
		if checkErr := checkPipelineError(err, tc.message); checkErr != nil {
			t.Fatalf("%s: %v (error: %v)", tc.name, checkErr, err)
		}
	}
	requireDirNames(t, outDir)
}

func TestMissingTesseractCleansUpAndFailsClearly(t *testing.T) {
	outDir := t.TempDir()
	tempRoot := t.TempDir()
	t.Setenv("SCANBOX_TESSERACT", "/nonexistent/tesseract")
	t.Setenv("TMPDIR", tempRoot)
	_, err := SavePages([]string{fixture(t, "page1.jpg")}, OutputOptions{
		Stem:    "NoOcr",
		Folder:  outDir,
		OCR:     true,
		Combine: true,
	})
	requirePipelineError(t, err, "tesseract is not installed or not on PATH")
	requireDirNames(t, outDir)
	requireDirNames(t, tempRoot)
}

func TestFailedOverwriteLeavesExistingFileIntact(t *testing.T) {
	outDir := t.TempDir()
	options := OutputOptions{
		Stem:      "OverOCR",
		Folder:    outDir,
		OCR:       false,
		Overwrite: true,
		Combine:   true,
	}
	created, err := SavePages([]string{fixture(t, "page1.jpg")}, options)
	if err != nil {
		t.Fatalf("initial SavePages: %v", err)
	}
	original, err := os.ReadFile(created[0])
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	t.Setenv("SCANBOX_TESSERACT", "/nonexistent/tesseract")
	options.OCR = true
	_, err = SavePages([]string{fixture(t, "page1.jpg")}, options)
	requirePipelineError(t, err, "tesseract")
	after, err := os.ReadFile(created[0])
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if !bytes.Equal(after, original) {
		t.Fatal("existing PDF changed after failed OCR overwrite")
	}
	requireDirNames(t, outDir, "OverOCR.pdf")
}
