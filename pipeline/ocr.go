package pipeline

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const (
	ocrTimeout      = 300 * time.Second
	execDetailLimit = 2000
)

func ocrPageToPDF(pageImage, workDir string, index int, options resolvedOptions) (string, error) {
	outBase := filepath.Join(workDir, fmt.Sprintf("ocr-%03d", index+1))
	if err := ocrPage(pageImage, outBase, options); err != nil {
		return "", err
	}
	return outBase + ".pdf", nil
}

func ocrPage(pageImage, outBase string, options resolvedOptions) error {
	executable := os.Getenv("SCANBOX_TESSERACT")
	if executable == "" {
		executable = "tesseract"
	}
	args := []string{
		pageImage,
		outBase,
		"-l",
		options.ocrLanguages,
		"--dpi",
		fmt.Sprintf("%d", options.dpi),
	}
	if tessdata := tessdataDir(); tessdata != "" {
		args = append(args, "--tessdata-dir", tessdata)
	}
	args = append(args, "pdf")
	return runTesseract(executable, args)
}

func runTesseract(executable string, args []string) error {
	ctx, cancel := context.WithTimeout(context.Background(), ocrTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, executable, args...)
	output, err := cmd.CombinedOutput()
	if err == nil {
		return nil
	}
	if ctx.Err() == context.DeadlineExceeded {
		return &PipelineError{
			Message: fmt.Sprintf("tesseract timed out after %d seconds", int(ocrTimeout/time.Second)),
		}
	}
	if isExecutableNotFound(err) {
		return &PipelineError{Message: "tesseract is not installed or not on PATH"}
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return &PipelineError{Message: tesseractExitMessage(exitErr.ExitCode(), string(output))}
	}
	return pipelineErrorf("tesseract failed to start: %v", err)
}

func isExecutableNotFound(err error) bool {
	return errors.Is(err, exec.ErrNotFound) ||
		errors.Is(err, os.ErrNotExist) ||
		errors.Is(err, syscall.ENOENT)
}

func tesseractExitMessage(exitCode int, output string) string {
	detail := strings.TrimSpace(output)
	if len(detail) > execDetailLimit {
		detail = detail[len(detail)-execDetailLimit:]
	}
	if detail == "" {
		return fmt.Sprintf("tesseract failed with exit code %d", exitCode)
	}
	return fmt.Sprintf("tesseract failed with exit code %d: %s", exitCode, detail)
}

func tessdataDir() string {
	if override := os.Getenv("SCANBOX_TESSDATA"); override != "" {
		return override
	}
	for _, candidate := range tessdataCandidates() {
		if hasTraineddata(candidate) {
			return candidate
		}
	}
	return ""
}

func tessdataCandidates() []string {
	var candidates []string
	if executable, err := os.Executable(); err == nil {
		candidates = append(candidates, filepath.Join(filepath.Dir(executable), "tessdata"))
	}
	if cwd, err := os.Getwd(); err == nil {
		candidates = append(candidates,
			filepath.Join(cwd, "tessdata"),
			filepath.Join(cwd, "..", "tessdata"),
		)
	}
	return candidates
}

func hasTraineddata(dir string) bool {
	matches, err := filepath.Glob(filepath.Join(dir, "*.traineddata"))
	return err == nil && len(matches) > 0
}
