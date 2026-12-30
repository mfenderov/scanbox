// Package pipeline saves scanned page images as PDF or JPG files, with
// optional OCR through Tesseract.
package pipeline

import (
	"fmt"
	"os"
	"path/filepath"
)

// OutputFormat is the output file format. Supported values are "pdf" and "jpg".
type OutputFormat = string

// OutputOptions controls how page images are written.
//
// Fmt defaults to "pdf" when empty. OCRLanguages defaults to "deu+eng" when
// empty, and DPI defaults to 300 when zero. OCR and Combine are plain bools, so
// callers must set them explicitly: the Go zero values mean OCR=false and
// Combine=false (one PDF per page, not a combined multipage PDF).
type OutputOptions struct {
	Stem         string
	Folder       string
	Fmt          string // "pdf" (default when empty) or "jpg"
	OCR          bool
	OCRLanguages string // default "deu+eng" when empty
	DPI          int    // default 300 when 0
	Combine      bool   // true: one multipage PDF; false: one PDF per page
	Overwrite    bool   // only valid for combined PDF output
}

// PipelineError reports a user-facing pipeline failure.
type PipelineError struct {
	Message string
}

func (e *PipelineError) Error() string {
	return e.Message
}

func pipelineErrorf(format string, args ...any) error {
	return &PipelineError{Message: fmt.Sprintf(format, args...)}
}

const (
	defaultOCRLanguages = "deu+eng"
	defaultDPI          = 300
)

type resolvedOptions struct {
	stem         string
	folder       string
	format       string
	ocr          bool
	ocrLanguages string
	dpi          int
	combine      bool
	overwrite    bool
}

func resolveOptions(options OutputOptions) resolvedOptions {
	format := options.Fmt
	if format == "" {
		format = "pdf"
	}
	ocrLanguages := options.OCRLanguages
	if ocrLanguages == "" {
		ocrLanguages = defaultOCRLanguages
	}
	dpi := options.DPI
	if dpi == 0 {
		dpi = defaultDPI
	}
	return resolvedOptions{
		stem:         options.Stem,
		folder:       options.Folder,
		format:       format,
		ocr:          options.OCR,
		ocrLanguages: ocrLanguages,
		dpi:          dpi,
		combine:      options.Combine,
		overwrite:    options.Overwrite,
	}
}

func validateRequest(pageImages []string, options resolvedOptions) error {
	if err := validateFormatAndPages(pageImages, options); err != nil {
		return err
	}
	if options.overwrite && (options.format != "pdf" || !options.combine) {
		return &PipelineError{Message: "overwrite requires combined PDF output"}
	}
	if options.dpi <= 0 {
		return &PipelineError{Message: "dpi must be a positive number"}
	}
	if !isDirectory(options.folder) {
		return pipelineErrorf("Target folder does not exist: %s", options.folder)
	}
	return validatePageImages(pageImages)
}

func validateFormatAndPages(pageImages []string, options resolvedOptions) error {
	if options.format != "pdf" && options.format != "jpg" {
		return pipelineErrorf("Unsupported output format: %s", options.format)
	}
	if len(pageImages) == 0 {
		return &PipelineError{Message: "No page images to save"}
	}
	return nil
}

func validatePageImages(pageImages []string) error {
	for _, pageImage := range pageImages {
		if !isFile(pageImage) {
			return pipelineErrorf("Page image not found: %s", pageImage)
		}
	}
	return nil
}

func isDirectory(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func pathExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// SavePages writes pageImages to options.Folder and returns the created paths
// in the original page order.
func SavePages(pageImages []string, options OutputOptions) ([]string, error) {
	resolved := resolveOptions(options)
	if err := validateRequest(pageImages, resolved); err != nil {
		return nil, err
	}
	if resolved.format == "jpg" {
		return saveJPGPages(pageImages, resolved)
	}
	if !resolved.combine {
		return savePDFsPerPage(pageImages, resolved)
	}
	return saveCombinedPDF(pageImages, resolved)
}

func saveCombinedPDF(pageImages []string, options resolvedOptions) ([]string, error) {
	stem := options.stem
	if !options.overwrite {
		stem = reserveStem(options.stem, func(candidate string) bool {
			return pathExists(combinedPDFPath(options.folder, candidate))
		})
	}
	destination := combinedPDFPath(options.folder, stem)
	data, err := buildCombinedPDF(pageImages, options, stem)
	if err != nil {
		return nil, err
	}
	if err := writeOutput(destination, data, options.overwrite); err != nil {
		return nil, err
	}
	return []string{destination}, nil
}

func buildCombinedPDF(pageImages []string, options resolvedOptions, stem string) ([]byte, error) {
	if !options.ocr {
		return assembleImagePDF(pageImages, options.dpi, stem)
	}
	return withWorkDir(func(workDir string) ([]byte, error) {
		pagePDFs := make([]string, 0, len(pageImages))
		for index, pageImage := range pageImages {
			pagePDF, err := ocrPageToPDF(pageImage, workDir, index, options)
			if err != nil {
				return nil, err
			}
			pagePDFs = append(pagePDFs, pagePDF)
		}
		return mergePDFs(pagePDFs, workDir)
	})
}

func savePDFsPerPage(pageImages []string, options resolvedOptions) ([]string, error) {
	stem := reserveStem(options.stem, func(candidate string) bool {
		return anyPageFileExists(options.folder, candidate, len(pageImages), "pdf")
	})
	if !options.ocr {
		return createPagePDFs(pageImages, options, stem, "")
	}
	return withWorkDir(func(workDir string) ([]string, error) {
		return createPagePDFs(pageImages, options, stem, workDir)
	})
}

func createPagePDFs(pageImages []string, options resolvedOptions, stem, workDir string) ([]string, error) {
	created := make([]string, 0, len(pageImages))
	for index, pageImage := range pageImages {
		data, err := buildPagePDF(pageImage, options, stem, workDir, index)
		if err != nil {
			return nil, err
		}
		destination := pageOutputPath(options.folder, stem, index+1, "pdf")
		if err := writeNewFile(destination, data); err != nil {
			return nil, err
		}
		created = append(created, destination)
	}
	return created, nil
}

func buildPagePDF(pageImage string, options resolvedOptions, stem, workDir string, index int) ([]byte, error) {
	if !options.ocr {
		return assembleImagePDF([]string{pageImage}, options.dpi, stem)
	}
	pagePDF, err := ocrPageToPDF(pageImage, workDir, index, options)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(pagePDF)
	if err != nil {
		return nil, pipelineErrorf("Could not assemble PDF from pages: %v", err)
	}
	return data, nil
}

func saveJPGPages(pageImages []string, options resolvedOptions) ([]string, error) {
	stem := reserveStem(options.stem, func(candidate string) bool {
		return anyPageFileExists(options.folder, candidate, len(pageImages), "jpg")
	})
	created := make([]string, 0, len(pageImages))
	for index, pageImage := range pageImages {
		destination := pageOutputPath(options.folder, stem, index+1, "jpg")
		if err := copyNewFile(pageImage, destination); err != nil {
			return nil, err
		}
		created = append(created, destination)
	}
	return created, nil
}

func combinedPDFPath(folder, stem string) string {
	return filepath.Join(folder, stem+".pdf")
}

func pageOutputPath(folder, stem string, pageNumber int, extension string) string {
	return filepath.Join(folder, fmt.Sprintf("%s_%03d.%s", stem, pageNumber, extension))
}

func anyPageFileExists(folder, stem string, pageCount int, extension string) bool {
	for number := 1; number <= pageCount; number++ {
		if pathExists(pageOutputPath(folder, stem, number, extension)) {
			return true
		}
	}
	return false
}

func reserveStem(stem string, isTaken func(string) bool) string {
	for counter := 0; ; counter++ {
		candidate := stem
		if counter > 0 {
			candidate = fmt.Sprintf("%s-%d", stem, counter)
		}
		if !isTaken(candidate) {
			return candidate
		}
	}
}
