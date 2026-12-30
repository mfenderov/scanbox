package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/mfenderov/scanbox/config"
	"github.com/mfenderov/scanbox/server"
)

// Version is the CLI version. Release builds override it with -ldflags.
var Version = "0.3.0"

const defaultHost = "127.0.0.1"
const defaultPort = 8765

const usage = `usage: scanbox [--config PATH] [--host HOST] [--port PORT] [--version] [--help]

Tiny local web UI and library for eSCL network scanners

options:
  --config PATH  path to config JSON (default: SCANBOX_CONFIG, else ~/.config/scanbox/config.json)
  --host HOST    bind address (default: 127.0.0.1)
  --port PORT    bind port (default: 8765)
  --version      print version and exit
  -h, --help     show this help and exit`

type cliOptions struct {
	config  string
	host    string
	port    int
	help    bool
	version bool
}

func defaultOptions() cliOptions {
	return cliOptions{host: defaultHost, port: defaultPort}
}

func parsePort(raw string) (int, error) {
	if raw == "" || strings.TrimLeft(raw, "0123456789") != "" {
		return 0, fmt.Errorf("invalid port: %s", raw)
	}
	port, err := strconv.Atoi(raw)
	if err != nil || port > 65535 {
		return 0, fmt.Errorf("invalid port: %s", raw)
	}
	return port, nil
}

func parseArgs(args []string) (cliOptions, error) {
	options := defaultOptions()
	for index := 0; index < len(args); index++ {
		arg := args[index]
		name := arg
		inlineValue := ""
		hasInline := false
		if equals := strings.Index(arg, "="); equals >= 0 {
			name = arg[:equals]
			inlineValue = arg[equals+1:]
			hasInline = true
		}
		switch name {
		case "--help", "-h":
			if hasInline {
				return options, fmt.Errorf("unrecognized argument: %s", arg)
			}
			options.help = true
		case "--version":
			if hasInline {
				return options, fmt.Errorf("unrecognized argument: %s", arg)
			}
			options.version = true
		case "--config", "--host", "--port":
			value := inlineValue
			if !hasInline {
				if index+1 >= len(args) {
					return options, fmt.Errorf("argument %s: expected one argument", name)
				}
				index++
				value = args[index]
			}
			switch name {
			case "--config":
				options.config = value
			case "--host":
				options.host = value
			case "--port":
				port, err := parsePort(value)
				if err != nil {
					return options, err
				}
				options.port = port
			}
		default:
			return options, fmt.Errorf("unrecognized argument: %s", arg)
		}
	}
	return options, nil
}

func expandHome(value string) string {
	if value == "~" {
		home, err := os.UserHomeDir()
		if err == nil {
			return home
		}
		return value
	}
	if strings.HasPrefix(value, "~/") {
		home, err := os.UserHomeDir()
		if err == nil {
			return filepath.Join(home, value[2:])
		}
	}
	return value
}

func defaultConfigPath() string {
	if envPath := os.Getenv("SCANBOX_CONFIG"); envPath != "" {
		return expandHome(envPath)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ".config/scanbox/config.json"
	}
	return filepath.Join(home, ".config", "scanbox", "config.json")
}

func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func instanceURL(host string, port int) string {
	return fmt.Sprintf("http://%s", net.JoinHostPort(host, strconv.Itoa(port)))
}

func probeHost(host string) string {
	switch host {
	case "", "0.0.0.0":
		return "127.0.0.1"
	case "::":
		return "::1"
	default:
		return host
	}
}

func clickableURL(url string) string {
	info, err := os.Stdout.Stat()
	if err != nil || info.Mode()&os.ModeCharDevice == 0 {
		return url
	}
	return "\x1b]8;;" + url + "\x1b\\" + url + "\x1b]8;;\x1b\\"
}

type runningInstance struct {
	pid int
}

func httpClient() *http.Client {
	return &http.Client{
		Timeout: 1500 * time.Millisecond,
		Transport: &http.Transport{
			Proxy: nil,
		},
	}
}

func probeScanbox(host string, port int) *runningInstance {
	base := fmt.Sprintf("http://%s", net.JoinHostPort(probeHost(host), strconv.Itoa(port)))
	client := httpClient()
	response, err := client.Get(base + "/api/instance")
	if err == nil {
		defer response.Body.Close()
		if response.StatusCode == http.StatusOK {
			var payload struct {
				Name string `json:"name"`
				PID  int    `json:"pid"`
			}
			if json.NewDecoder(response.Body).Decode(&payload) == nil && payload.Name == "Scanbox" {
				if payload.PID > 1 {
					return &runningInstance{pid: payload.PID}
				}
				return &runningInstance{}
			}
		}
	}
	response, err = client.Get(base + "/manifest.webmanifest")
	if err != nil {
		return nil
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil
	}
	var manifest struct {
		Name string `json:"name"`
	}
	if json.NewDecoder(response.Body).Decode(&manifest) == nil && manifest.Name == "Scanbox" {
		return &runningInstance{}
	}
	return nil
}

func logFilePath() string {
	cacheDir, err := os.UserCacheDir()
	if err != nil {
		cacheDir = os.TempDir()
	}
	return filepath.Join(cacheDir, "scanbox", "scanbox.log")
}

func readLogTail(lines int) string {
	content, err := os.ReadFile(logFilePath())
	if err != nil {
		return ""
	}
	all := strings.Split(strings.TrimRight(string(content), "\n"), "\n")
	if len(all) > lines {
		all = all[len(all)-lines:]
	}
	return strings.Join(all, "\n")
}

func openBrowser(url string) {
	if os.Getenv("SCANBOX_NO_OPEN") != "" {
		return
	}
	var command string
	var args []string
	switch runtime.GOOS {
	case "windows":
		command = "rundll32"
		args = []string{"url.dll,FileProtocolHandler", url}
	case "darwin":
		command = "open"
		args = []string{url}
	default:
		if _, err := os.Stat("/mnt/c/Windows/System32/cmd.exe"); err == nil {
			command = "/mnt/c/Windows/System32/cmd.exe"
			args = []string{"/c", "start", "", url}
		} else if _, err := exec.LookPath("xdg-open"); err == nil {
			command = "xdg-open"
			args = []string{url}
		} else {
			return
		}
	}
	cmd := exec.Command(command, args...)
	detachProcess(cmd)
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = nil
	if err := cmd.Start(); err == nil {
		_ = cmd.Process.Release()
	}
}

func runForeground(configPath string, options cliOptions) int {
	cfg, err := config.Load(configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "scanbox: %v\n", err)
		return 1
	}
	address := net.JoinHostPort(options.host, strconv.Itoa(options.port))
	listener, err := net.Listen("tcp", address)
	if err != nil {
		if isAddrInUse(err) {
			fmt.Fprintf(os.Stderr, "scanbox: listen %s: EADDRINUSE (address already in use)\n", address)
		} else {
			fmt.Fprintf(os.Stderr, "scanbox: %v\n", err)
		}
		return 1
	}
	server := &http.Server{Handler: server.New(cfg, server.Options{})}

	signals, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignals()

	serveErr := make(chan error, 1)
	go func() {
		serveErr <- server.Serve(listener)
	}()
	fmt.Printf("Scanbox running at %s\n", clickableURL(instanceURL(options.host, options.port)))

	select {
	case <-signals.Done():
		shutdownContext, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdownContext)
		_ = server.Close()
		return 0
	case err := <-serveErr:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			fmt.Fprintf(os.Stderr, "scanbox: %v\n", err)
			return 1
		}
		return 0
	}
}

func waitForInstance(host string, port int, expectedPID int, childDone <-chan error) (bool, error) {
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case err := <-childDone:
			if err == nil {
				err = errors.New("process exited with status 0")
			}
			return false, err
		default:
		}
		if instance := probeScanbox(host, port); instance != nil && instance.pid == expectedPID {
			return true, nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return false, errors.New("timed out waiting for server")
}

func runLauncher(configPath string, options cliOptions) int {
	url := instanceURL(options.host, options.port)
	existing := probeScanbox(options.host, options.port)
	if existing != nil {
		if existing.pid == 0 {
			fmt.Printf("Scanbox is already running at %s\n", clickableURL(url))
			openBrowser(url)
			return 0
		}
		_ = terminateProcess(existing.pid)
		stopDeadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(stopDeadline) {
			current := probeScanbox(options.host, options.port)
			if current == nil || current.pid != existing.pid {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		stillRunning := probeScanbox(options.host, options.port)
		if stillRunning != nil && stillRunning.pid == existing.pid {
			fmt.Fprintf(os.Stderr, "scanbox: could not stop running instance (pid %d)\n", existing.pid)
			return 1
		}
	}

	executable, err := os.Executable()
	if err != nil {
		fmt.Fprintf(os.Stderr, "scanbox: %v\n", err)
		return 1
	}
	if resolved, err := filepath.EvalSymlinks(executable); err == nil {
		executable = resolved
	}
	logPath := logFilePath()
	if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "scanbox: %v\n", err)
		return 1
	}
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		fmt.Fprintf(os.Stderr, "scanbox: %v\n", err)
		return 1
	}
	defer logFile.Close()

	child := exec.Command(executable,
		"--config", configPath,
		"--host", options.host,
		"--port", strconv.Itoa(options.port),
	)
	child.Env = append(os.Environ(), "SCANBOX_FOREGROUND=1")
	child.Stdin = nil
	child.Stdout = logFile
	child.Stderr = logFile
	detachProcess(child)
	if err := child.Start(); err != nil {
		fmt.Fprintf(os.Stderr, "scanbox: %v\n", err)
		return 1
	}
	childDone := make(chan error, 1)
	go func() {
		childDone <- child.Wait()
	}()

	ready, err := waitForInstance(options.host, options.port, child.Process.Pid, childDone)
	if !ready {
		fmt.Fprintln(os.Stderr, "scanbox: failed to start server")
		if tail := readLogTail(6); tail != "" {
			fmt.Fprintln(os.Stderr, tail)
		}
		_ = err
		return 1
	}
	fmt.Printf("Scanbox running at %s\n", clickableURL(url))
	openBrowser(url)
	return 0
}

// Run executes the CLI and returns the process exit code.
func Run(args []string) int {
	options, err := parseArgs(args)
	if err != nil {
		fmt.Fprintf(os.Stderr, "scanbox: %v\n", err)
		fmt.Fprintln(os.Stderr, "Try 'scanbox --help' for more information.")
		return 2
	}
	if options.help {
		fmt.Println(usage)
		return 0
	}
	if options.version {
		fmt.Printf("scanbox %s\n", Version)
		return 0
	}
	configPath := options.config
	if configPath == "" {
		configPath = defaultConfigPath()
	}
	configPath = filepath.Clean(expandHome(configPath))
	if !filepath.IsAbs(configPath) {
		if absolute, err := filepath.Abs(configPath); err == nil {
			configPath = absolute
		}
	}
	if !isFile(configPath) {
		fmt.Fprintf(os.Stderr, "scanbox: config file not found: %s\n", configPath)
		fmt.Fprintln(os.Stderr, "Create one from examples/config.json and place it at that path, or pass --config PATH or set SCANBOX_CONFIG.")
		return 2
	}
	if os.Getenv("SCANBOX_FOREGROUND") == "1" {
		return runForeground(configPath, options)
	}
	return runLauncher(configPath, options)
}
