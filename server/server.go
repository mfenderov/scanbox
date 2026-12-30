package server

import (
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mfenderov/scanbox/config"
	"github.com/mfenderov/scanbox/formmodel"
	"github.com/mfenderov/scanbox/pipeline"
	"github.com/mfenderov/scanbox/scanner"
)

//go:embed templates/*.html static/*
var embeddedFS embed.FS

var (
	templates = template.Must(template.New("scanbox").Funcs(template.FuncMap{
		"urlencode": urlencode,
	}).ParseFS(embeddedFS, "templates/*.html"))
	staticFS = mustSub(embeddedFS, "static")
)

func mustSub(fsys fs.FS, dir string) fs.FS {
	sub, err := fs.Sub(fsys, dir)
	if err != nil {
		panic(err)
	}
	return sub
}

func urlencode(value string) string {
	return strings.ReplaceAll(url.QueryEscape(value), "+", "%20")
}

// ScannerLike is the scanner behavior used by the web server.
type ScannerLike interface {
	Capabilities() (scanner.Capabilities, error)
	Scan(settings scanner.ScanSettings) ([]byte, error)
}

// Options configures a Server. Zero values select production defaults.
type Options struct {
	ScannerFactory func(url string) ScannerLike
	SavePages      func(pages []string, options pipeline.OutputOptions) ([]string, error)
	SessionRoot    string
	CapabilityTTL  time.Duration
}

// SessionState holds per-browser-session scan state.
type SessionState struct {
	mu      sync.Mutex
	Pages   []string
	Counter int
	JobKey  string
	Output  string
}

// Server implements http.Handler for the Scanbox web UI.
type Server struct {
	cfg            config.Config
	scannerFactory func(string) ScannerLike
	savePages      func([]string, pipeline.OutputOptions) ([]string, error)
	sessionRoot    string
	capabilityTTL  time.Duration

	sessionsMu sync.Mutex
	sessions   map[string]*SessionState

	capMu    sync.Mutex
	capCache map[string]capabilityCacheEntry
}

type capabilityCacheEntry struct {
	expires      time.Time
	capabilities scanner.Capabilities
}

type pageData struct {
	DefaultFolder        string
	DefaultFolderDisplay string
	DefaultName          string
	Scanners             []config.Scanner
	DefaultScanner       string
	Options              formmodel.FormOptions
	LoadOptions          bool
	Error                string
	Saved                *savedResult
}

type optionsData struct {
	Options        formmodel.FormOptions
	LoadOptions    bool
	DefaultScanner string
}

type savedResult struct {
	Status string
	Path   string
}

type resultData struct {
	Error string
	Saved *savedResult
}

type subdir struct {
	Name string
	Path string
}

type shortcut struct {
	Label string
	Path  string
}

type browserData struct {
	Path        string
	DisplayPath string
	Parent      string
	Subdirs     []subdir
	Shortcuts   []shortcut
}

// New creates a Scanbox HTTP handler.
func New(cfg config.Config, opts Options) *Server {
	scannerFactory := opts.ScannerFactory
	if scannerFactory == nil {
		scannerFactory = func(baseURL string) ScannerLike {
			return scanner.NewEscLScanner(baseURL, scanner.Options{})
		}
	}
	savePages := opts.SavePages
	if savePages == nil {
		savePages = pipeline.SavePages
	}
	sessionRoot := opts.SessionRoot
	if sessionRoot == "" {
		if cacheDir, err := os.UserCacheDir(); err == nil && cacheDir != "" {
			sessionRoot = filepath.Join(cacheDir, "scanbox", "sessions")
		} else {
			sessionRoot = filepath.Join(os.TempDir(), "scanbox", "sessions")
		}
	}
	ttl := opts.CapabilityTTL
	if ttl == 0 {
		ttl = 5 * time.Minute
	}
	return &Server{
		cfg:            cfg,
		scannerFactory: scannerFactory,
		savePages:      savePages,
		sessionRoot:    sessionRoot,
		capabilityTTL:  ttl,
		sessions:       make(map[string]*SessionState),
		capCache:       make(map[string]capabilityCacheEntry),
	}
}

type responder struct {
	w         http.ResponseWriter
	setCookie string
}

func (r *responder) send(status int, contentType string, body []byte, headers map[string]string) {
	header := r.w.Header()
	header.Set("Content-Type", contentType)
	header.Set("Content-Length", strconv.Itoa(len(body)))
	for key, value := range headers {
		header.Set(key, value)
	}
	if r.setCookie != "" {
		header.Set("Set-Cookie", r.setCookie)
	}
	r.w.WriteHeader(status)
	_, _ = r.w.Write(body)
}

func (r *responder) sendText(status int, contentType, body string) {
	r.send(status, contentType, []byte(body), nil)
}

func notFound(resp *responder) {
	resp.sendText(http.StatusNotFound, "text/plain; charset=utf-8", "Not found")
}

func internalError(resp *responder) {
	resp.sendText(http.StatusInternalServerError, "text/plain; charset=utf-8", "Internal server error")
}

func renderTemplate(name string, data any) (string, error) {
	var builder strings.Builder
	if err := templates.ExecuteTemplate(&builder, name, data); err != nil {
		return "", err
	}
	// html/template escaping turns literal plus signs into &#43; (a UTF-7
	// safeguard). Plus is inert in HTML text and quoted attributes; restore
	// it so rendered markup matches the reference templates.
	return strings.ReplaceAll(builder.String(), "&#43;", "+"), nil
}

func sendTemplate(resp *responder, status int, name string, data any) {
	html, err := renderTemplate(name, data)
	if err != nil {
		internalError(resp)
		return
	}
	resp.send(status, "text/html; charset=utf-8", []byte(html), nil)
}

// ServeHTTP handles all Scanbox routes.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	sid, state, created, err := s.sessionFor(r)
	if err != nil {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("Internal server error"))
		return
	}
	resp := &responder{w: w}
	if created {
		resp.setCookie = "scanbox_sid=" + sid + "; Path=/; SameSite=Lax"
	}
	s.route(resp, r, sid, state)
}

func (s *Server) route(resp *responder, r *http.Request, sid string, state *SessionState) {
	pathname := r.URL.Path
	if r.Method == http.MethodGet {
		switch {
		case pathname == "/":
			s.handleIndex(resp)
		case strings.HasPrefix(pathname, "/static/"):
			s.handleStatic(resp, strings.TrimPrefix(pathname, "/static/"))
		case pathname == "/browse":
			s.handleBrowse(resp, r)
		case pathname == "/options":
			s.handleOptions(resp, r)
		case pathname == "/document":
			s.handleDocument(resp, state)
		case pathname == "/api/instance":
			s.handleInstance(resp)
		case pathname == "/manifest.webmanifest":
			s.handleEmbeddedStatic(resp, "manifest.webmanifest", "application/manifest+json; charset=utf-8")
		case pathname == "/sw.js":
			s.handleEmbeddedStatic(resp, "sw.js", "text/javascript; charset=utf-8")
		default:
			notFound(resp)
		}
		return
	}
	if r.Method == http.MethodPost {
		if pathname != "/scan" {
			notFound(resp)
			return
		}
		s.handleScanRequest(resp, r, sid, state)
		return
	}
	notFound(resp)
}

func (s *Server) handleIndex(resp *responder) {
	scanners := s.cfg.ScannerChoices()
	defaultScanner := ""
	if len(scanners) > 0 {
		defaultScanner = scanners[0].URL
	}
	defaultFolder := ""
	if len(s.cfg.Folders) > 0 {
		defaultFolder = s.cfg.Folders[0].Path
	}
	var options formmodel.FormOptions
	loadOptions := false
	if defaultScanner != "" {
		if capabilities, ok := s.cachedCapabilities(defaultScanner); ok {
			options = formmodel.BuildFormOptions(capabilities, s.cfg, "")
		} else {
			options = formmodel.BuildFormOptions(formmodel.FallbackCapabilities(), s.cfg, "")
			loadOptions = true
		}
	} else {
		options = formmodel.BuildFormOptions(formmodel.FallbackCapabilities(), s.cfg, "")
	}
	sendTemplate(resp, http.StatusOK, "page.html", pageData{
		DefaultFolder:        defaultFolder,
		DefaultFolderDisplay: displayPath(defaultFolder),
		DefaultName:          defaultName(),
		Scanners:             scanners,
		DefaultScanner:       defaultScanner,
		Options:              options,
		LoadOptions:          loadOptions,
	})
}

func (s *Server) handleStatic(resp *responder, relative string) {
	name, ok := safeStaticName(relative)
	if !ok {
		notFound(resp)
		return
	}
	data, err := fs.ReadFile(staticFS, name)
	if err != nil {
		notFound(resp)
		return
	}
	resp.send(http.StatusOK, staticContentType(name), data, nil)
}

func safeStaticName(relative string) (string, bool) {
	if relative == "" || strings.HasPrefix(relative, "/") || strings.Contains(relative, "\\") {
		return "", false
	}
	for _, segment := range strings.Split(relative, "/") {
		if segment == ".." {
			return "", false
		}
	}
	name := strings.TrimPrefix(path.Clean("/"+relative), "/")
	if name == "" || name == "." || !fs.ValidPath(name) {
		return "", false
	}
	return name, true
}

var staticTypes = map[string]string{
	".css":         "text/css; charset=utf-8",
	".js":          "text/javascript; charset=utf-8",
	".png":         "image/png",
	".svg":         "image/svg+xml",
	".webmanifest": "application/manifest+json; charset=utf-8",
}

func staticContentType(name string) string {
	if contentType, ok := staticTypes[strings.ToLower(path.Ext(name))]; ok {
		return contentType
	}
	return "application/octet-stream"
}

func (s *Server) handleEmbeddedStatic(resp *responder, name, contentType string) {
	data, err := fs.ReadFile(staticFS, name)
	if err != nil {
		notFound(resp)
		return
	}
	resp.send(http.StatusOK, contentType, data, nil)
}

func (s *Server) handleOptions(resp *responder, r *http.Request) {
	choices := s.cfg.ScannerChoices()
	allowed := make([]string, 0, len(choices))
	for _, choice := range choices {
		allowed = append(allowed, choice.URL)
	}
	scannerURL := r.URL.Query().Get("scanner")
	if !containsString(allowed, scannerURL) {
		scannerURL = ""
		if len(allowed) > 0 {
			scannerURL = allowed[0]
		}
	}
	var options formmodel.FormOptions
	if scannerURL != "" {
		options = s.optionsFor(scannerURL)
	} else {
		options = formmodel.BuildFormOptions(formmodel.FallbackCapabilities(), s.cfg, "")
	}
	sendTemplate(resp, http.StatusOK, "_options.html", optionsData{Options: options})
}

func (s *Server) optionsFor(scannerURL string) formmodel.FormOptions {
	capabilities, err := s.capabilitiesFor(scannerURL)
	if err != nil {
		notice := fmt.Sprintf("Could not read printer capabilities: %s", err.Error())
		return formmodel.BuildFormOptions(formmodel.FallbackCapabilities(), s.cfg, notice)
	}
	return formmodel.BuildFormOptions(capabilities, s.cfg, "")
}

func (s *Server) handleBrowse(resp *responder, r *http.Request) {
	query := r.URL.Query()
	requested := ""
	if query.Has("path") {
		requested = query.Get("path")
	} else {
		requested = query.Get("folder")
	}
	folder := s.browseStart(requested)
	sendTemplate(resp, http.StatusOK, "_browser.html", s.browserContext(folder))
}

func (s *Server) handleDocument(resp *responder, state *SessionState) {
	state.mu.Lock()
	output := state.Output
	state.mu.Unlock()
	if output == "" {
		notFound(resp)
		return
	}
	data, err := os.ReadFile(output)
	if err != nil {
		notFound(resp)
		return
	}
	fileName := strings.ReplaceAll(filepath.Base(output), `"`, "")
	resp.send(http.StatusOK, documentContentType(output), data, map[string]string{
		"Content-Disposition": fmt.Sprintf(`inline; filename="%s"`, fileName),
	})
}

var documentTypes = map[string]string{
	".pdf":  "application/pdf",
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".png":  "image/png",
}

func documentContentType(file string) string {
	if contentType, ok := documentTypes[strings.ToLower(filepath.Ext(file))]; ok {
		return contentType
	}
	return "application/octet-stream"
}

func (s *Server) handleInstance(resp *responder) {
	body := fmt.Sprintf(`{"name":"Scanbox","pid":%d}`, os.Getpid())
	resp.send(http.StatusOK, "application/json; charset=utf-8", []byte(body), nil)
}

func (s *Server) handleScanRequest(resp *responder, r *http.Request, sid string, state *SessionState) {
	body, err := readBody(r)
	if err != nil {
		internalError(resp)
		return
	}
	s.handleScan(resp, sid, state, parseFormBody(body))
}

func readBody(r *http.Request) (string, error) {
	data, err := io.ReadAll(io.LimitReader(r.Body, 1_000_001))
	if err != nil {
		return "", err
	}
	if len(data) > 1_000_000 {
		return "", errors.New("Request body too large")
	}
	return string(data), nil
}

func parseFormBody(body string) map[string]string {
	values, _ := url.ParseQuery(body)
	form := make(map[string]string, len(values))
	for key, list := range values {
		if len(list) == 0 {
			form[key] = ""
			continue
		}
		form[key] = list[0]
	}
	return form
}

func (s *Server) handleScan(resp *responder, sid string, state *SessionState, form map[string]string) {
	state.mu.Lock()
	defer state.mu.Unlock()

	pageAdded := ""
	fail := func(err error) {
		if pageAdded != "" {
			s.finishFailed(state, pageAdded)
		}
		sendTemplate(resp, http.StatusOK, "_result.html", resultData{Error: err.Error()})
	}

	scannerURL, err := s.resolveScannerURL(form)
	if err != nil {
		fail(err)
		return
	}
	capabilities, err := s.capabilitiesFor(scannerURL)
	if err != nil {
		fail(err)
		return
	}
	request, err := formmodel.ParseScanForm(form, capabilities, s.cfg, s.resolveFolder)
	if err != nil {
		fail(err)
		return
	}
	data, err := s.scannerFactory(scannerURL).Scan(request.Settings)
	if err != nil {
		fail(err)
		return
	}
	key := jobKey(request, scannerURL)
	combined := request.Combine && request.Fmt == "pdf"
	newDocument := !combined || state.JobKey != key
	outputOptions := pipeline.OutputOptions{
		Stem:         request.Name,
		Folder:       request.Folder,
		Fmt:          request.Fmt,
		OCR:          request.OCR,
		OCRLanguages: s.cfg.OCRLanguage(),
		DPI:          request.Resolution,
		Combine:      request.Combine,
		Overwrite:    false,
	}

	var output string
	var pagesCount int
	if newDocument {
		s.startNewDocument(state, key)
		page, err := s.addPage(sid, state, data)
		if err != nil {
			fail(err)
			return
		}
		pageAdded = page
		saved, err := s.savePages([]string{pageAdded}, outputOptions)
		if err != nil {
			fail(err)
			return
		}
		if len(saved) == 0 {
			fail(errors.New("Save returned no output"))
			return
		}
		output = saved[0]
		pagesCount = 1
	} else {
		if state.Output == "" {
			fail(errors.New("Current document path is missing"))
			return
		}
		page, err := s.addPage(sid, state, data)
		if err != nil {
			fail(err)
			return
		}
		pageAdded = page
		outputOptions.Stem = stemWithoutExt(filepath.Base(state.Output))
		outputOptions.Folder = filepath.Dir(state.Output)
		outputOptions.Overwrite = true
		pages := append([]string(nil), state.Pages...)
		saved, err := s.savePages(pages, outputOptions)
		if err != nil {
			fail(err)
			return
		}
		if len(saved) == 0 {
			fail(errors.New("Save returned no output"))
			return
		}
		output = saved[0]
		pagesCount = len(state.Pages)
	}

	s.markSaved(state, output, combined)
	status := fmt.Sprintf("Page %d added", pagesCount)
	if newDocument {
		status = fmt.Sprintf("Page %d saved", pagesCount)
	}
	sendTemplate(resp, http.StatusOK, "_result.html", resultData{
		Saved: &savedResult{Status: status, Path: displayPath(output)},
	})
}

func (s *Server) resolveScannerURL(form map[string]string) (string, error) {
	choices := s.cfg.ScannerChoices()
	chosen := form["scanner"]
	if chosen == "" && len(choices) > 0 {
		chosen = choices[0].URL
	}
	for _, choice := range choices {
		if choice.URL == chosen {
			return chosen, nil
		}
	}
	return "", errors.New("Pick a valid printer.")
}

func (s *Server) resolveFolder(folder string) (string, error) {
	if folder == "" || !s.isValidTarget(folder) {
		return "", errors.New("Pick a valid target folder.")
	}
	real, ok := realPathOrNull(folder)
	if !ok {
		return "", errors.New("Pick a valid target folder.")
	}
	return real, nil
}

func jobKey(request formmodel.ScanRequest, scannerURL string) string {
	settings := request.Settings
	parts := []any{
		request.Name,
		request.Folder,
		request.Fmt,
		settings.Resolution,
		settings.ColorMode,
		settings.Intent,
		settings.InputSource,
		fmt.Sprintf("%dx%d", settings.PageWidth, settings.PageHeight),
		request.OCR,
		request.Combine,
		scannerURL,
	}
	encoded, _ := json.Marshal(parts)
	return string(encoded)
}

func (s *Server) addPage(sid string, state *SessionState, data []byte) (string, error) {
	folder := filepath.Join(s.sessionRoot, sid)
	if err := os.MkdirAll(folder, 0o755); err != nil {
		return "", err
	}
	index := state.Counter
	state.Counter++
	filePath := filepath.Join(folder, fmt.Sprintf("page-%04d.jpg", index))
	if err := os.WriteFile(filePath, data, 0o644); err != nil {
		return "", err
	}
	state.Pages = append(state.Pages, filePath)
	return filePath, nil
}

func (s *Server) startNewDocument(state *SessionState, key string) {
	for _, page := range state.Pages {
		removeFile(page)
	}
	state.Pages = nil
	state.JobKey = key
}

func (s *Server) markSaved(state *SessionState, output string, combined bool) {
	state.Output = output
	if combined {
		return
	}
	for _, page := range state.Pages {
		removeFile(page)
	}
	state.Pages = nil
	state.JobKey = ""
}

func (s *Server) finishFailed(state *SessionState, page string) {
	kept := make([]string, 0, len(state.Pages))
	for _, entry := range state.Pages {
		if entry != page {
			kept = append(kept, entry)
		}
	}
	state.Pages = kept
	removeFile(page)
	if len(state.Pages) == 0 {
		state.JobKey = ""
	}
}

func removeFile(filePath string) {
	_ = os.Remove(filePath)
}

func stemWithoutExt(base string) string {
	return strings.TrimSuffix(base, filepath.Ext(base))
}

func (s *Server) capabilitiesFor(scannerURL string) (scanner.Capabilities, error) {
	if capabilities, ok := s.cachedCapabilities(scannerURL); ok {
		return capabilities, nil
	}
	capabilities, err := s.scannerFactory(scannerURL).Capabilities()
	if err != nil {
		return scanner.Capabilities{}, err
	}
	s.capMu.Lock()
	s.capCache[scannerURL] = capabilityCacheEntry{
		expires:      time.Now().Add(s.capabilityTTL),
		capabilities: capabilities,
	}
	s.capMu.Unlock()
	return capabilities, nil
}

func (s *Server) cachedCapabilities(scannerURL string) (scanner.Capabilities, bool) {
	s.capMu.Lock()
	defer s.capMu.Unlock()
	entry, ok := s.capCache[scannerURL]
	if !ok || !entry.expires.After(time.Now()) {
		return scanner.Capabilities{}, false
	}
	return entry.capabilities, true
}

func (s *Server) browseRoots() []string {
	raw := s.cfg.BrowseRoots
	if len(raw) == 0 {
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			home = os.Getenv("HOME")
		}
		if home == "" {
			home = string(filepath.Separator)
		}
		raw = []string{home}
	}
	roots := make([]string, 0, len(raw))
	for _, root := range raw {
		if real, ok := realPathOrNull(root); ok {
			roots = append(roots, real)
			continue
		}
		abs, err := filepath.Abs(root)
		if err != nil {
			abs = root
		}
		roots = append(roots, abs)
	}
	return roots
}

func (s *Server) isBrowseable(candidate string) bool {
	real, ok := realPathOrNull(candidate)
	if !ok {
		return false
	}
	info, err := os.Stat(real)
	if err != nil || !info.IsDir() {
		return false
	}
	for _, root := range s.browseRoots() {
		if isWithin(real, root) {
			return true
		}
	}
	return false
}

func (s *Server) isValidTarget(folder string) bool {
	if !s.isBrowseable(folder) {
		return false
	}
	real, ok := realPathOrNull(folder)
	if !ok {
		return false
	}
	return isWritableDirectory(real)
}

func (s *Server) browseStart(requested string) string {
	if requested != "" && s.isBrowseable(requested) {
		if real, ok := realPathOrNull(requested); ok {
			return real
		}
	}
	for _, folder := range s.cfg.Folders {
		if s.isBrowseable(folder.Path) {
			if real, ok := realPathOrNull(folder.Path); ok {
				return real
			}
		}
	}
	roots := s.browseRoots()
	if len(roots) > 0 {
		return roots[0]
	}
	return "."
}

func (s *Server) browserContext(folder string) browserData {
	shortcuts := make([]shortcut, 0)
	for _, configured := range s.cfg.Folders {
		if s.isBrowseable(configured.Path) {
			shortcuts = append(shortcuts, shortcut{Label: configured.Label, Path: configured.Path})
		}
	}
	entries, err := os.ReadDir(folder)
	names := make([]string, 0, len(entries))
	if err == nil {
		for _, entry := range entries {
			names = append(names, entry.Name())
		}
	}
	sort.Slice(names, func(i, j int) bool {
		left := strings.ToLower(names[i])
		right := strings.ToLower(names[j])
		if left != right {
			return left < right
		}
		return names[i] < names[j]
	})
	subdirs := make([]subdir, 0)
	for _, name := range names {
		if strings.HasPrefix(name, ".") {
			continue
		}
		candidate := filepath.Join(folder, name)
		if s.isBrowseable(candidate) {
			subdirs = append(subdirs, subdir{Name: name, Path: candidate})
		}
	}
	parent := ""
	parentPath := filepath.Dir(folder)
	if parentPath != folder && s.isBrowseable(parentPath) {
		parent = parentPath
	}
	return browserData{
		Path:        folder,
		DisplayPath: displayPath(folder),
		Parent:      parent,
		Subdirs:     subdirs,
		Shortcuts:   shortcuts,
	}
}

func realPathOrNull(value string) (string, bool) {
	if value == "" {
		return "", false
	}
	abs, err := filepath.Abs(value)
	if err != nil {
		return "", false
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", false
	}
	return real, true
}

func isWithin(candidate, root string) bool {
	relative, err := filepath.Rel(root, candidate)
	if err != nil {
		return false
	}
	return relative == "." || (!strings.HasPrefix(relative, "..") && !filepath.IsAbs(relative))
}

func isWritableDirectory(directory string) bool {
	info, err := os.Stat(directory)
	if err != nil || !info.IsDir() {
		return false
	}
	if info.Mode().Perm()&0o222 == 0 {
		return false
	}
	probe, err := os.CreateTemp(directory, ".scanbox-write-*")
	if err != nil {
		return false
	}
	name := probe.Name()
	_ = probe.Close()
	_ = os.Remove(name)
	return true
}

func displayPath(value string) string {
	if value == "/mnt/c" {
		return `C:\`
	}
	if strings.HasPrefix(value, "/mnt/c/") {
		return `C:\` + strings.ReplaceAll(strings.TrimPrefix(value, "/mnt/c/"), "/", `\`)
	}
	return value
}

func defaultName() string {
	now := time.Now()
	return fmt.Sprintf("Scan_%04d-%02d-%02d_%02d%02d",
		now.Year(), int(now.Month()), now.Day(), now.Hour(), now.Minute())
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func (s *Server) sessionFor(r *http.Request) (string, *SessionState, bool, error) {
	cookieID := ""
	if cookie, err := r.Cookie("scanbox_sid"); err == nil {
		cookieID = cookie.Value
	}
	if isValidSessionID(cookieID) {
		s.sessionsMu.Lock()
		state, ok := s.sessions[cookieID]
		s.sessionsMu.Unlock()
		if ok {
			return cookieID, state, false, nil
		}
	}
	state := &SessionState{}
	for {
		sid, err := newSessionID()
		if err != nil {
			return "", nil, false, err
		}
		s.sessionsMu.Lock()
		if _, exists := s.sessions[sid]; !exists {
			s.sessions[sid] = state
			s.sessionsMu.Unlock()
			return sid, state, true, nil
		}
		s.sessionsMu.Unlock()
	}
}

func newSessionID() (string, error) {
	var buffer [8]byte
	if _, err := rand.Read(buffer[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(buffer[:]), nil
}

func isValidSessionID(value string) bool {
	if len(value) != 16 {
		return false
	}
	for i := 0; i < len(value); i++ {
		ch := value[i]
		if !((ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f')) {
			return false
		}
	}
	return true
}
