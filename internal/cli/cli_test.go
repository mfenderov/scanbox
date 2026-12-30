package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

var testBinary string

func TestMain(m *testing.M) {
	tempDir, err := os.MkdirTemp("", "scanbox-cli-test-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	root, err := findModuleRoot()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	testBinary = filepath.Join(tempDir, "scanbox")
	build := exec.Command("go", "build", "-o", testBinary, "./cmd/scanbox")
	build.Dir = root
	if output, err := build.CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "build scanbox: %v\n%s", err, output)
		os.Exit(1)
	}
	code := m.Run()
	_ = os.RemoveAll(tempDir)
	os.Exit(code)
}

func findModuleRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errors.New("go.mod not found")
		}
		dir = parent
	}
}

type commandResult struct {
	code   int
	stdout string
	stderr string
}

func runCLI(t *testing.T, env []string, args ...string) commandResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, testBinary, args...)
	cmd.Env = append(os.Environ(), env...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	code := 0
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			code = exitErr.ExitCode()
		} else {
			t.Fatalf("run cli: %v", err)
		}
	}
	return commandResult{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

func testEnv(t *testing.T) []string {
	t.Helper()
	cache := filepath.Join(t.TempDir(), "cache")
	return []string{"SCANBOX_NO_OPEN=1", "XDG_CACHE_HOME=" + cache}
}

func tempConfig(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	file := filepath.Join(dir, "config.json")
	content, err := json.Marshal(map[string]any{
		"scanners":     []any{},
		"folders":      []any{},
		"browse_roots": []string{dir},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, content, 0o644); err != nil {
		t.Fatal(err)
	}
	return file
}

func freePort(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	return listener.Addr().(*net.TCPAddr).Port
}

type instancePayload struct {
	Name string `json:"name"`
	PID  int    `json:"pid"`
}

func probeInstance(port int) (*instancePayload, error) {
	client := &http.Client{Timeout: time.Second}
	response, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/api/instance", port))
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("status %d", response.StatusCode)
	}
	var payload instancePayload
	if err := json.NewDecoder(response.Body).Decode(&payload); err != nil {
		return nil, err
	}
	return &payload, nil
}

func waitGone(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if syscall.Kill(pid, 0) != nil {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("pid %d still alive", pid)
}

func killProcess(t *testing.T, pid int) {
	t.Helper()
	_ = syscall.Kill(pid, syscall.SIGTERM)
	waitGone(t, pid)
}

func TestVersion(t *testing.T) {
	result := runCLI(t, testEnv(t), "--version")
	if result.code != 0 {
		t.Fatalf("code %d stderr %s", result.code, result.stderr)
	}
	if !strings.HasPrefix(result.stdout, "scanbox ") {
		t.Fatalf("unexpected stdout %q", result.stdout)
	}
}

func TestHelp(t *testing.T) {
	result := runCLI(t, testEnv(t), "--help")
	if result.code != 0 || !strings.Contains(result.stdout, "--config PATH") {
		t.Fatalf("unexpected result %+v", result)
	}
}

func TestMissingConfig(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing.json")
	result := runCLI(t, testEnv(t), "--config", missing)
	if result.code != 2 || !strings.Contains(result.stderr, "config file not found") {
		t.Fatalf("unexpected result %+v", result)
	}
}

func TestStartsDetachedBackgroundServerAndRestarts(t *testing.T) {
	env := testEnv(t)
	configPath := tempConfig(t)
	port := freePort(t)
	args := []string{"--config", configPath, "--host", "127.0.0.1", "--port", fmt.Sprintf("%d", port)}

	first := runCLI(t, env, args...)
	if first.code != 0 {
		t.Fatalf("first run failed: %d %s", first.code, first.stderr)
	}
	if !strings.Contains(first.stdout, fmt.Sprintf("Scanbox running at http://127.0.0.1:%d", port)) {
		t.Fatalf("unexpected stdout %q", first.stdout)
	}
	instance, err := probeInstance(port)
	if err != nil {
		t.Fatalf("probe first: %v", err)
	}
	t.Cleanup(func() {
		if syscall.Kill(instance.PID, 0) == nil {
			_ = syscall.Kill(instance.PID, syscall.SIGTERM)
		}
	})
	if instance.Name != "Scanbox" || instance.PID < 2 {
		t.Fatalf("unexpected instance %+v", instance)
	}
	response, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/", port))
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("index status %d", response.StatusCode)
	}

	second := runCLI(t, env, args...)
	if second.code != 0 {
		t.Fatalf("second run failed: %d %s", second.code, second.stderr)
	}
	restarted, err := probeInstance(port)
	if err != nil {
		t.Fatalf("probe second: %v", err)
	}
	if restarted.PID == instance.PID {
		t.Fatalf("pid did not change: %d", restarted.PID)
	}
	waitGone(t, instance.PID)
	killProcess(t, restarted.PID)
}

func TestReportsEADDRINUSEWhenPortOwnedByAnotherService(t *testing.T) {
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer fake.Close()
	address := fake.Listener.Addr().(*net.TCPAddr)
	result := runCLI(t, testEnv(t),
		"--config", tempConfig(t),
		"--host", "127.0.0.1",
		"--port", fmt.Sprintf("%d", address.Port),
	)
	if result.code != 1 {
		t.Fatalf("expected exit 1, got %d stdout=%s stderr=%s", result.code, result.stdout, result.stderr)
	}
	if !strings.Contains(result.stderr, "failed to start server") || !strings.Contains(result.stderr, "EADDRINUSE") {
		t.Fatalf("unexpected stderr %q", result.stderr)
	}
}

func TestOlderScanboxWithoutPIDIsReportedRunning(t *testing.T) {
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/manifest.webmanifest" {
			w.Header().Set("Content-Type", "application/manifest+json")
			_, _ = w.Write([]byte(`{"name":"Scanbox"}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer fake.Close()
	address := fake.Listener.Addr().(*net.TCPAddr)
	result := runCLI(t, testEnv(t),
		"--config", tempConfig(t),
		"--host", "127.0.0.1",
		"--port", fmt.Sprintf("%d", address.Port),
	)
	if result.code != 0 || !strings.Contains(result.stdout, "already running") {
		t.Fatalf("unexpected result %+v", result)
	}
}
