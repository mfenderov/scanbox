package server

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/mfenderov/scanbox/config"
	"github.com/mfenderov/scanbox/pipeline"
	"github.com/mfenderov/scanbox/scanner"
)

const (
	firstScanner  = "http://scanner.test/eSCL"
	secondScanner = "http://canon.test/eSCL"
)

func makeCapabilities(mutate ...func(*scanner.Capabilities)) scanner.Capabilities {
	capabilities := scanner.Capabilities{
		MakeAndModel:    "Fake DeskJet 2700",
		Resolutions:     []int{75, 100, 200, 300, 600, 1200},
		ColorModes:      []string{"BlackAndWhite1", "Grayscale8", "RGB24"},
		InputSources:    []string{"Platen"},
		Intents:         []string{"Document", "Photo", "TextAndGraphic", "Preview"},
		ContentTypes:    []string{"Photo", "Text", "TextAndPhoto"},
		DocumentFormats: []string{"image/jpeg", "application/pdf"},
		MinWidth:        8,
		MaxWidth:        2550,
		MinHeight:       8,
		MaxHeight:       3508,
		SupportsDuplex:  false,
	}
	for _, apply := range mutate {
		apply(&capabilities)
	}
	return capabilities
}

type fakeScanner struct {
	mu              sync.Mutex
	calls           []scanner.ScanSettings
	capabilityCalls int
	result          []byte
	scanErr         error
	capabilitiesErr error
	capabilities    scanner.Capabilities
}

func newFakeScanner(capabilities scanner.Capabilities) *fakeScanner {
	return &fakeScanner{
		result:       []byte("fake-jpeg-data"),
		capabilities: capabilities,
	}
}

func (f *fakeScanner) Capabilities() (scanner.Capabilities, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.capabilityCalls++
	if f.capabilitiesErr != nil {
		return scanner.Capabilities{}, f.capabilitiesErr
	}
	return f.capabilities, nil
}

func (f *fakeScanner) Scan(settings scanner.ScanSettings) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, settings)
	if f.scanErr != nil {
		return nil, f.scanErr
	}
	return append([]byte(nil), f.result...), nil
}

func (f *fakeScanner) setCapabilities(capabilities scanner.Capabilities) {
	f.mu.Lock()
	f.capabilities = capabilities
	f.mu.Unlock()
}

func (f *fakeScanner) setScanError(err error) {
	f.mu.Lock()
	f.scanErr = err
	f.mu.Unlock()
}

func (f *fakeScanner) setCapabilitiesError(err error) {
	f.mu.Lock()
	f.capabilitiesErr = err
	f.mu.Unlock()
}

func (f *fakeScanner) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func (f *fakeScanner) call(index int) scanner.ScanSettings {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[index]
}

func (f *fakeScanner) capabilityCallCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.capabilityCalls
}

type savedEntry struct {
	pages   []string
	options pipeline.OutputOptions
}

type testEnv struct {
	t        *testing.T
	tmp      string
	folder   string
	server   *Server
	http     *httptest.Server
	baseURL  string
	scanners map[string]*fakeScanner
	first    *fakeScanner
	second   *fakeScanner

	mu       sync.Mutex
	urls     []string
	saved    []savedEntry
	failNext bool
}

func makeEnv(t *testing.T, configure ...func(*config.Config)) *testEnv {
	t.Helper()
	tmp, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("eval temp dir: %v", err)
	}
	folder := filepath.Join(tmp, "scans")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatalf("create scans folder: %v", err)
	}
	cfg := config.Config{
		OCRLanguages: "deu+eng",
		DefaultDPI:   300,
		BrowseRoots:  []string{tmp},
		Scanners: []config.Scanner{
			{Label: "Fake HP", URL: firstScanner},
			{Label: "Fake Canon", URL: secondScanner},
		},
		Folders: []config.Folder{
			{Label: "Windows Scans", Path: folder},
			{Label: "Documents", Path: tmp},
		},
	}
	for _, apply := range configure {
		apply(&cfg)
	}
	first := newFakeScanner(makeCapabilities())
	second := newFakeScanner(makeCapabilities())
	env := &testEnv{
		t:        t,
		tmp:      tmp,
		folder:   folder,
		scanners: map[string]*fakeScanner{firstScanner: first, secondScanner: second},
		first:    first,
		second:   second,
	}
	srv := New(cfg, Options{
		ScannerFactory: func(scannerURL string) ScannerLike {
			env.mu.Lock()
			env.urls = append(env.urls, scannerURL)
			env.mu.Unlock()
			instance, ok := env.scanners[scannerURL]
			if !ok {
				panic(fmt.Sprintf("unexpected scanner url: %s", scannerURL))
			}
			return instance
		},
		SavePages:   env.fakeSavePages,
		SessionRoot: filepath.Join(tmp, "sessions"),
	})
	env.server = srv
	env.http = httptest.NewServer(srv)
	env.baseURL = env.http.URL
	t.Cleanup(env.http.Close)
	return env
}

func (e *testEnv) fakeSavePages(pages []string, options pipeline.OutputOptions) ([]string, error) {
	e.mu.Lock()
	if e.failNext {
		e.failNext = false
		e.mu.Unlock()
		return nil, errors.New("OCR failed")
	}
	e.saved = append(e.saved, savedEntry{
		pages:   append([]string(nil), pages...),
		options: options,
	})
	e.mu.Unlock()

	extension := "pdf"
	if options.Fmt == "jpg" {
		extension = "jpg"
	}
	output := filepath.Join(options.Folder, options.Stem+"."+extension)
	if !options.Overwrite {
		counter := 1
		baseStem := options.Stem
		for {
			if _, err := os.Stat(output); errors.Is(err, os.ErrNotExist) {
				break
			}
			output = filepath.Join(options.Folder, fmt.Sprintf("%s-%d.%s", baseStem, counter, extension))
			counter++
		}
	}
	if err := os.WriteFile(output, []byte(fmt.Sprintf("output-%d", len(pages))), 0o644); err != nil {
		return nil, err
	}
	return []string{output}, nil
}

func (e *testEnv) savedEntries() []savedEntry {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]savedEntry(nil), e.saved...)
}

func (e *testEnv) savedCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.saved)
}

func (e *testEnv) setFailNext(value bool) {
	e.mu.Lock()
	e.failNext = value
	e.mu.Unlock()
}

func (e *testEnv) client() *testClient {
	return &testClient{
		baseURL: e.baseURL,
		httpClient: &http.Client{
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

type testClient struct {
	baseURL    string
	cookie     string
	httpClient *http.Client
}

type testResponse struct {
	status      int
	contentType string
	headers     http.Header
	body        string
	buffer      []byte
}

func (c *testClient) request(method, pathname string, form url.Values) *testResponse {
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	request, err := http.NewRequest(method, c.baseURL+pathname, body)
	if err != nil {
		panic(err)
	}
	if form != nil {
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if c.cookie != "" {
		request.Header.Set("Cookie", c.cookie)
	}
	response, err := c.httpClient.Do(request)
	if err != nil {
		panic(err)
	}
	defer response.Body.Close()
	setCookie := response.Header.Get("Set-Cookie")
	if setCookie != "" {
		c.cookie = strings.Split(setCookie, ";")[0]
	}
	buffer, err := io.ReadAll(response.Body)
	if err != nil {
		panic(err)
	}
	return &testResponse{
		status:      response.StatusCode,
		contentType: response.Header.Get("Content-Type"),
		headers:     response.Header,
		body:        string(buffer),
		buffer:      buffer,
	}
}

func (c *testClient) openForm() *testResponse {
	return c.request(http.MethodGet, "/", nil)
}

func (c *testClient) raw(method, pathname string) *testResponse {
	return c.request(method, pathname, nil)
}

type selectOption struct {
	value    string
	selected bool
}

var (
	selectPattern = regexp.MustCompile(`(?s)<select\b[^>]*>.*?</select>`)
	optionPattern = regexp.MustCompile(`<option\b[^>]*>`)
	valuePattern  = regexp.MustCompile(`value="([^"]*)"`)
	selectedWord  = regexp.MustCompile(`\bselected\b`)
)

func selectOptions(t *testing.T, html, name string) []selectOption {
	t.Helper()
	namePattern := regexp.MustCompile(`name="` + regexp.QuoteMeta(name) + `"`)
	for _, tag := range selectPattern.FindAllString(html, -1) {
		if !namePattern.MatchString(tag) {
			continue
		}
		var options []selectOption
		for _, optionTag := range optionPattern.FindAllString(tag, -1) {
			value := ""
			if match := valuePattern.FindStringSubmatch(optionTag); match != nil {
				value = match[1]
			}
			options = append(options, selectOption{
				value:    value,
				selected: selectedWord.MatchString(optionTag),
			})
		}
		return options
	}
	t.Fatalf("select %s not found", name)
	return nil
}

func selectValues(t *testing.T, html, name string) []string {
	t.Helper()
	options := selectOptions(t, html, name)
	values := make([]string, 0, len(options))
	for _, option := range options {
		values = append(values, option.value)
	}
	return values
}

func selectedValue(t *testing.T, html, name string) string {
	t.Helper()
	var selected []selectOption
	for _, option := range selectOptions(t, html, name) {
		if option.selected {
			selected = append(selected, option)
		}
	}
	if len(selected) != 1 {
		t.Fatalf("select %s selected=%v", name, selected)
	}
	return selected[0].value
}

var htmlUnescaper = strings.NewReplacer(
	"&amp;", "&",
	"&lt;", "<",
	"&gt;", ">",
	"&quot;", `"`,
	"&#34;", `"`,
	"&#39;", "'",
)

func unescapeHTML(text string) string {
	return htmlUnescaper.Replace(text)
}

func makeScanForm(folder string, overrides map[string]string) url.Values {
	form := url.Values{}
	form.Set("scanner", firstScanner)
	form.Set("name", "My Scan")
	form.Set("folder", folder)
	form.Set("fmt", "pdf")
	form.Set("dpi", "300")
	form.Set("color", "RGB24")
	form.Set("input_source", "Platen")
	form.Set("intent", "Document")
	form.Set("page_size", "2480x3508")
	form.Set("ocr", "on")
	form.Set("combine", "on")
	for key, value := range overrides {
		form.Set(key, value)
	}
	return form
}

func scan(env *testEnv, client *testClient, overrides map[string]string) *testResponse {
	folder := env.folder
	if value, ok := overrides["folder"]; ok {
		folder = value
	}
	return client.request(http.MethodPost, "/scan", makeScanForm(folder, overrides))
}

func assertContains(t *testing.T, text string, expected ...string) {
	t.Helper()
	for _, item := range expected {
		if !strings.Contains(text, item) {
			t.Errorf("missing: %s", item)
		}
	}
}

func assertAbsent(t *testing.T, text string, unexpected ...string) {
	t.Helper()
	for _, item := range unexpected {
		if strings.Contains(text, item) {
			t.Errorf("unexpected: %s", item)
		}
	}
}

func assertEqual[T comparable](t *testing.T, got, want T, label string) {
	t.Helper()
	if got != want {
		t.Errorf("%s: got %v, want %v", label, got, want)
	}
}

func assertStringsEqual(t *testing.T, got, want []string, label string) {
	t.Helper()
	if len(got) != len(want) {
		t.Errorf("%s: got %v, want %v", label, got, want)
		return
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("%s: got %v, want %v", label, got, want)
			return
		}
	}
}

func TestIndexRendersInstantlyWithoutWaitingForCapabilities(t *testing.T) {
	env := makeEnv(t)
	client := env.client()
	response := client.openForm()
	assertEqual(t, response.status, http.StatusOK, "status")
	if !strings.HasPrefix(response.contentType, "text/html") {
		t.Errorf("content type: %s", response.contentType)
	}
	text := unescapeHTML(response.body)
	assertContains(t, text,
		"Scanbox",
		`id="scanform"`,
		`name="scanner"`,
		"Fake HP",
		"Fake Canon",
		`name="name"`,
		"Scan_",
		fmt.Sprintf(`name="folder" value="%s"`, env.folder),
		fmt.Sprintf(`id="folder-display">%s<`, env.folder),
		`id="folder-dialog"`,
		`hx-get="/browse"`,
		`hx-post="/scan"`,
		`hx-target="#result"`,
		"Scan page",
		"Combine into single document",
		"OCR (German + English)",
		"Black & white",
		"Grayscale",
		"Colour",
		"Flatbed",
		"A4 (210 × 297 mm)",
		"PDF",
		"JPG",
		`rel="manifest" href="/manifest.webmanifest"`,
		"serviceWorker.register('/sw.js')",
		`hx-get="/options?scanner=http%3A%2F%2Fscanner.test%2FeSCL"`,
		`hx-trigger="load"`,
		`hx-swap="outerHTML"`,
	)
	assertAbsent(t, text, "Save PDF", "Pages (", "Add existing PDF", "PDF/A", "PNG")
	assertEqual(t, env.first.capabilityCallCount(), 0, "capability calls before options fetch")
	assertEqual(t, selectedValue(t, response.body, "scanner"), firstScanner, "selected scanner")
	assertStringsEqual(t, selectValues(t, response.body, "dpi"), []string{"100", "200", "300", "600"}, "dpi options")
	assertEqual(t, selectedValue(t, response.body, "dpi"), "300", "selected dpi")
	assertStringsEqual(t, selectValues(t, response.body, "color"), []string{"RGB24", "Grayscale8", "BlackAndWhite1"}, "color options")
	assertEqual(t, selectedValue(t, response.body, "color"), "RGB24", "selected color")
	assertStringsEqual(t, selectValues(t, response.body, "input_source"), []string{"Platen"}, "input source options")
	assertEqual(t, selectedValue(t, response.body, "input_source"), "Platen", "selected input source")
	assertStringsEqual(t, selectValues(t, response.body, "intent"), []string{"Document", "Photo", "TextAndGraphic"}, "intent options")
	assertEqual(t, selectedValue(t, response.body, "intent"), "Document", "selected intent")
	assertStringsEqual(t, selectValues(t, response.body, "page_size"), []string{"2480x3508", "1748x2480"}, "page size options")
	assertEqual(t, selectedValue(t, response.body, "page_size"), "2480x3508", "selected page size")
	assertStringsEqual(t, selectValues(t, response.body, "fmt"), []string{"pdf", "jpg"}, "format options")
	assertEqual(t, selectedValue(t, response.body, "fmt"), "pdf", "selected format")
	if !strings.HasPrefix(client.cookie, "scanbox_sid=") {
		t.Errorf("cookie: %q", client.cookie)
	}

	query := url.Values{"scanner": {firstScanner}}.Encode()
	options := client.request(http.MethodGet, "/options?"+query, nil)
	assertEqual(t, options.status, http.StatusOK, "options status")
	assertEqual(t, env.first.capabilityCallCount(), 1, "capability calls after options fetch")
	if strings.Contains(options.body, `hx-trigger="load"`) {
		t.Error("options fragment must not include load trigger")
	}
	optionsText := unescapeHTML(options.body)
	assertContains(t, optionsText,
		"1200 dpi",
		"Preview (fast)",
		"Text & graphics",
		"A4 (210 × 297 mm)",
		"Letter (216 × 279 mm)",
		"Maximum",
	)
	assertStringsEqual(t, selectValues(t, options.body, "dpi"), []string{"75", "100", "200", "300", "600", "1200"}, "real dpi options")
	assertEqual(t, selectedValue(t, options.body, "dpi"), "300", "selected real dpi")
	assertStringsEqual(t, selectValues(t, options.body, "color"), []string{"BlackAndWhite1", "Grayscale8", "RGB24"}, "real color options")
	assertStringsEqual(t, selectValues(t, options.body, "intent"), []string{"Document", "Photo", "TextAndGraphic", "Preview"}, "real intent options")
	assertStringsEqual(t, selectValues(t, options.body, "page_size"), []string{"2480x3508", "2550x3300", "1748x2480", "2550x3508"}, "real page size options")

	cached := client.openForm()
	if !strings.Contains(unescapeHTML(cached.body), "1200 dpi") {
		t.Error("cached index should render real capabilities")
	}
	if strings.Contains(cached.body, `hx-trigger="load"`) {
		t.Error("cached index must not include load trigger")
	}
	assertEqual(t, env.first.capabilityCallCount(), 1, "capability calls after cached index")
}

func TestOptionsFragmentForOtherScannerUsesItsCapabilities(t *testing.T) {
	env := makeEnv(t)
	env.second.setCapabilities(makeCapabilities(func(capabilities *scanner.Capabilities) {
		capabilities.MakeAndModel = "Canon Test"
		capabilities.Resolutions = []int{200, 400}
		capabilities.ColorModes = []string{"Grayscale8"}
		capabilities.InputSources = []string{"Platen", "Feeder"}
		capabilities.Intents = []string{"Document"}
		capabilities.MinWidth = 8
		capabilities.MaxWidth = 2480
		capabilities.MinHeight = 8
		capabilities.MaxHeight = 3508
	}))
	client := env.client()
	client.openForm()
	query := url.Values{"scanner": {secondScanner}}.Encode()
	response := client.request(http.MethodGet, "/options?"+query, nil)
	assertEqual(t, response.status, http.StatusOK, "status")
	if !strings.HasPrefix(response.contentType, "text/html") {
		t.Errorf("content type: %s", response.contentType)
	}
	assertContains(t, response.body, `id="scan-options"`)
	assertStringsEqual(t, selectValues(t, response.body, "dpi"), []string{"200", "400"}, "dpi options")
	assertEqual(t, selectedValue(t, response.body, "dpi"), "200", "selected dpi")
	assertStringsEqual(t, selectValues(t, response.body, "color"), []string{"Grayscale8"}, "color options")
	assertStringsEqual(t, selectValues(t, response.body, "input_source"), []string{"Platen", "Feeder"}, "input source options")
	assertStringsEqual(t, selectValues(t, response.body, "intent"), []string{"Document"}, "intent options")
	assertContains(t, unescapeHTML(response.body), "Document feeder")
	assertAbsent(t, response.body, "1200 dpi")

	unknown := url.Values{"scanner": {"http://unknown.test/eSCL"}}.Encode()
	fallback := client.request(http.MethodGet, "/options?"+unknown, nil)
	assertStringsEqual(t, selectValues(t, fallback.body, "dpi"), []string{"75", "100", "200", "300", "600", "1200"}, "unknown scanner fallback")
}

func TestCapabilitiesFallbackNoticeServedByOptionsEndpoint(t *testing.T) {
	env := makeEnv(t)
	env.first.setCapabilitiesError(errors.New("Printer unreachable"))
	client := env.client()
	response := client.openForm()
	assertEqual(t, response.status, http.StatusOK, "status")
	assertEqual(t, env.first.capabilityCallCount(), 0, "index capability calls")
	assertContains(t, response.body, `hx-trigger="load"`)
	if strings.Contains(unescapeHTML(response.body), "Could not read printer capabilities") {
		t.Error("index must not render capability notice")
	}
	query := url.Values{"scanner": {firstScanner}}.Encode()
	options := client.request(http.MethodGet, "/options?"+query, nil)
	assertEqual(t, options.status, http.StatusOK, "options status")
	assertEqual(t, env.first.capabilityCallCount(), 1, "options capability calls")
	text := unescapeHTML(options.body)
	assertContains(t, text, "Could not read printer capabilities", "Printer unreachable")
	assertStringsEqual(t, selectValues(t, options.body, "dpi"), []string{"100", "200", "300", "600"}, "fallback dpi")
	assertEqual(t, selectedValue(t, options.body, "dpi"), "300", "selected fallback dpi")
}

func TestScanSavesAutomaticallyAndShowsOpenLink(t *testing.T) {
	env := makeEnv(t)
	client := env.client()
	client.openForm()
	response := scan(env, client, map[string]string{})
	assertEqual(t, response.status, http.StatusOK, "status")
	assertContains(t, response.body, "Page 1 saved", "Open scanned document", `href="/document"`)
	assertEqual(t, env.first.callCount(), 1, "scanner calls")
	settings := env.first.call(0)
	assertEqual(t, settings.Resolution, 300, "resolution")
	assertEqual(t, settings.ColorMode, "RGB24", "color mode")
	assertEqual(t, settings.InputSource, "Platen", "input source")
	assertEqual(t, settings.Intent, "Document", "intent")
	assertEqual(t, settings.PageWidth, 2480, "page width")
	assertEqual(t, settings.PageHeight, 3508, "page height")
	saved := env.savedEntries()
	assertEqual(t, len(saved), 1, "saved entries")
	if len(saved) != 1 {
		return
	}
	assertEqual(t, len(saved[0].pages), 1, "saved page count")
	assertEqual(t, saved[0].options.Stem, "My Scan", "stem")
	assertEqual(t, saved[0].options.Folder, env.folder, "folder")
	assertEqual(t, saved[0].options.Fmt, "pdf", "format")
	assertEqual(t, saved[0].options.OCR, true, "ocr")
	assertEqual(t, saved[0].options.OCRLanguages, "deu+eng", "ocr languages")
	assertEqual(t, saved[0].options.DPI, 300, "dpi")
	assertEqual(t, saved[0].options.Combine, true, "combine")
	assertEqual(t, saved[0].options.Overwrite, false, "overwrite")
}

func TestSecondScanAppendsToSameDocument(t *testing.T) {
	env := makeEnv(t)
	client := env.client()
	client.openForm()
	scan(env, client, map[string]string{})
	result := scan(env, client, map[string]string{})
	assertEqual(t, result.status, http.StatusOK, "status")
	assertContains(t, result.body, "Page 2 added", "Open scanned document")
	saved := env.savedEntries()
	assertEqual(t, len(saved), 2, "saved entries")
	if len(saved) == 2 {
		assertEqual(t, len(saved[1].pages), 2, "second saved pages")
		assertEqual(t, saved[1].options.Overwrite, true, "overwrite")
		assertEqual(t, saved[1].options.Stem, "My Scan", "stem")
		assertEqual(t, saved[1].options.Folder, env.folder, "folder")
	}
	content, err := os.ReadFile(filepath.Join(env.folder, "My Scan.pdf"))
	if err != nil {
		t.Fatalf("read output: %v", err)
	}
	assertEqual(t, string(content), "output-2", "document content")

	result = scan(env, client, map[string]string{})
	assertContains(t, result.body, "Page 3 added")
	content, err = os.ReadFile(filepath.Join(env.folder, "My Scan.pdf"))
	if err != nil {
		t.Fatalf("read output: %v", err)
	}
	assertEqual(t, string(content), "output-3", "third document content")
}

func TestCollidingNameKeepsOneDocument(t *testing.T) {
	env := makeEnv(t)
	existing := filepath.Join(env.folder, "My Scan.pdf")
	if err := os.WriteFile(existing, []byte("existing"), 0o644); err != nil {
		t.Fatalf("write existing: %v", err)
	}
	client := env.client()
	client.openForm()
	result := scan(env, client, map[string]string{})
	assertContains(t, result.body, "My Scan-1.pdf", "Page 1 saved")
	saved := env.savedEntries()
	assertEqual(t, saved[0].options.Stem, "My Scan", "first stem")
	assertEqual(t, saved[0].options.Overwrite, false, "first overwrite")

	result = scan(env, client, map[string]string{})
	assertContains(t, result.body, "Page 2 added")
	saved = env.savedEntries()
	assertEqual(t, saved[1].options.Stem, "My Scan-1", "second stem")
	assertEqual(t, saved[1].options.Overwrite, true, "second overwrite")
	content, err := os.ReadFile(existing)
	if err != nil {
		t.Fatalf("read existing: %v", err)
	}
	assertEqual(t, string(content), "existing", "original untouched")
	content, err = os.ReadFile(filepath.Join(env.folder, "My Scan-1.pdf"))
	if err != nil {
		t.Fatalf("read collided output: %v", err)
	}
	assertEqual(t, string(content), "output-2", "collided output content")
}

func TestUncombinedScanSavesSeparateDocuments(t *testing.T) {
	env := makeEnv(t)
	client := env.client()
	client.openForm()
	form := makeScanForm(env.folder, nil)
	form.Del("combine")
	first := client.request(http.MethodPost, "/scan", form)
	assertContains(t, first.body, "Page 1 saved")
	second := client.request(http.MethodPost, "/scan", form)
	assertContains(t, second.body, "Page 1 saved", "My Scan-1.pdf")
	saved := env.savedEntries()
	assertEqual(t, len(saved), 2, "saved entries")
	for _, entry := range saved {
		assertEqual(t, len(entry.pages), 1, "pages per save")
		assertEqual(t, entry.options.Combine, false, "combine")
		assertEqual(t, entry.options.Overwrite, false, "overwrite")
	}
}

func TestChangeNameStartsNewDocument(t *testing.T) {
	env := makeEnv(t)
	client := env.client()
	client.openForm()
	scan(env, client, map[string]string{"name": "First"})
	result := scan(env, client, map[string]string{"name": "Second"})
	assertContains(t, result.body, "Page 1 saved", "Second.pdf")
	saved := env.savedEntries()
	assertEqual(t, len(saved), 2, "saved entries")
	assertEqual(t, saved[1].options.Overwrite, false, "second overwrite")
	assertEqual(t, len(saved[1].pages), 1, "second pages")
	if _, err := os.Stat(filepath.Join(env.folder, "First.pdf")); err != nil {
		t.Errorf("First.pdf should exist: %v", err)
	}
}

func TestSelectPrinterUsesThatScannerAndStartsNewDocument(t *testing.T) {
	env := makeEnv(t)
	canon := env.second
	client := env.client()
	client.openForm()
	scan(env, client, map[string]string{})
	result := scan(env, client, map[string]string{"scanner": secondScanner})
	assertContains(t, result.body, "Page 1 saved", "My Scan-1.pdf")
	assertEqual(t, env.first.callCount(), 1, "first scanner calls")
	assertEqual(t, canon.callCount(), 1, "second scanner calls")
	saved := env.savedEntries()
	assertEqual(t, saved[1].options.Overwrite, false, "overwrite")
	assertEqual(t, len(saved[1].pages), 1, "pages")
}

func TestCustomScanSettingsPassedToScanner(t *testing.T) {
	env := makeEnv(t)
	canon := env.second
	canon.setCapabilities(makeCapabilities(func(capabilities *scanner.Capabilities) {
		capabilities.Resolutions = []int{200, 400}
		capabilities.ColorModes = []string{"Grayscale8"}
		capabilities.InputSources = []string{"Platen", "Feeder"}
		capabilities.Intents = []string{"Document"}
		capabilities.MinWidth = 8
		capabilities.MaxWidth = 2480
		capabilities.MinHeight = 8
		capabilities.MaxHeight = 3508
	}))
	client := env.client()
	client.openForm()
	result := scan(env, client, map[string]string{
		"scanner":      secondScanner,
		"dpi":          "400",
		"color":        "Grayscale8",
		"input_source": "Feeder",
		"intent":       "Document",
		"page_size":    "2480x3508",
	})
	assertEqual(t, result.status, http.StatusOK, "status")
	assertContains(t, result.body, "Page 1 saved")
	settings := canon.call(0)
	assertEqual(t, settings.Resolution, 400, "resolution")
	assertEqual(t, settings.ColorMode, "Grayscale8", "color mode")
	assertEqual(t, settings.InputSource, "Feeder", "input source")
	assertEqual(t, settings.Intent, "Document", "intent")
	assertEqual(t, settings.PageWidth, 2480, "page width")
	assertEqual(t, settings.PageHeight, 3508, "page height")
}

func TestScanDefaultsOptionalFields(t *testing.T) {
	env := makeEnv(t)
	client := env.client()
	client.openForm()
	form := makeScanForm(env.folder, nil)
	form.Del("input_source")
	form.Del("intent")
	form.Del("page_size")
	result := client.request(http.MethodPost, "/scan", form)
	assertEqual(t, result.status, http.StatusOK, "status")
	assertContains(t, result.body, "Page 1 saved")
	settings := env.first.call(0)
	assertEqual(t, settings.InputSource, "Platen", "input source")
	assertEqual(t, settings.Intent, "Document", "intent")
	assertEqual(t, settings.PageWidth, 2480, "page width")
	assertEqual(t, settings.PageHeight, 3508, "page height")
}

func TestScanErrorDoesNotAddPage(t *testing.T) {
	env := makeEnv(t)
	client := env.client()
	client.openForm()
	scan(env, client, map[string]string{})
	env.first.setScanError(errors.New("Scanner offline"))
	result := scan(env, client, map[string]string{})
	assertEqual(t, result.status, http.StatusOK, "status")
	assertContains(t, result.body, `role="alert"`, "Scanner offline")
	assertEqual(t, env.savedCount(), 1, "saved count after error")

	env.first.setScanError(nil)
	result = scan(env, client, map[string]string{})
	assertContains(t, result.body, "Page 2 added")
	saved := env.savedEntries()
	assertEqual(t, len(saved[1].pages), 2, "pages after recovery")
}

func TestSaveFailureKeepsPreviousDocument(t *testing.T) {
	env := makeEnv(t)
	client := env.client()
	client.openForm()
	scan(env, client, map[string]string{})
	content, err := os.ReadFile(filepath.Join(env.folder, "My Scan.pdf"))
	if err != nil {
		t.Fatalf("read output: %v", err)
	}
	assertEqual(t, string(content), "output-1", "initial content")

	env.setFailNext(true)
	result := scan(env, client, map[string]string{})
	assertContains(t, result.body, `role="alert"`, "OCR failed")
	content, err = os.ReadFile(filepath.Join(env.folder, "My Scan.pdf"))
	if err != nil {
		t.Fatalf("read output: %v", err)
	}
	assertEqual(t, string(content), "output-1", "content after failure")

	result = scan(env, client, map[string]string{})
	assertContains(t, result.body, "Page 2 added")
	content, err = os.ReadFile(filepath.Join(env.folder, "My Scan.pdf"))
	if err != nil {
		t.Fatalf("read output: %v", err)
	}
	assertEqual(t, string(content), "output-2", "content after recovery")
}

func TestDocumentEndpointServesLatestOutput(t *testing.T) {
	env := makeEnv(t)
	client := env.client()
	response := client.raw(http.MethodGet, "/document")
	assertEqual(t, response.status, http.StatusNotFound, "document before scan")
	client.openForm()
	scan(env, client, map[string]string{})
	response = client.raw(http.MethodGet, "/document")
	assertEqual(t, response.status, http.StatusOK, "document status")
	assertEqual(t, response.contentType, "application/pdf", "document content type")
	if !strings.HasPrefix(response.headers.Get("Content-Disposition"), "inline;") {
		t.Errorf("content disposition: %q", response.headers.Get("Content-Disposition"))
	}
	want, err := os.ReadFile(filepath.Join(env.folder, "My Scan.pdf"))
	if err != nil {
		t.Fatalf("read output: %v", err)
	}
	if !bytes.Equal(response.buffer, want) {
		t.Errorf("document bytes mismatch: got %q want %q", response.buffer, want)
	}

	other := env.client()
	response = other.raw(http.MethodGet, "/document")
	assertEqual(t, response.status, http.StatusNotFound, "other client document")
}

func TestScanRejectsInvalidInput(t *testing.T) {
	cases := []struct {
		name      string
		overrides map[string]string
		message   string
	}{
		{`name "../evil"`, map[string]string{"name": "../evil"}, "Name may only contain"},
		{`name ""`, map[string]string{"name": ""}, "Name may only contain"},
		{"folder /not/configured", map[string]string{"folder": "/not/configured"}, "valid target folder"},
		{"fmt docx", map[string]string{"fmt": "docx"}, "Unsupported format"},
		{"dpi 150", map[string]string{"dpi": "150"}, "Unsupported quality"},
		{"scanner evil", map[string]string{"scanner": "http://evil.test/eSCL"}, "valid printer"},
		{"color CMYK", map[string]string{"color": "CMYK"}, "Unsupported colour"},
		{"input_source Feeder", map[string]string{"input_source": "Feeder"}, "Unsupported input source"},
		{"intent Custom", map[string]string{"intent": "Custom"}, "Unsupported scan mode"},
		{"page_size 100x100", map[string]string{"page_size": "100x100"}, "Unsupported page size"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := makeEnv(t)
			client := env.client()
			client.openForm()
			result := scan(env, client, tc.overrides)
			assertEqual(t, result.status, http.StatusOK, "status")
			assertContains(t, result.body, `role="alert"`, tc.message)
			assertEqual(t, env.savedCount(), 0, "saved count")
			assertEqual(t, env.first.callCount(), 0, "scanner calls")
		})
	}
}

func TestScanAcceptsCustomBrowsedFolder(t *testing.T) {
	env := makeEnv(t)
	custom := filepath.Join(env.folder, "New Target")
	if err := os.Mkdir(custom, 0o755); err != nil {
		t.Fatalf("mkdir custom: %v", err)
	}
	client := env.client()
	client.openForm()
	result := scan(env, client, map[string]string{"folder": custom})
	assertEqual(t, result.status, http.StatusOK, "status")
	assertContains(t, result.body, "Open scanned document")
	saved := env.savedEntries()
	assertEqual(t, saved[0].options.Folder, custom, "saved folder")
	if _, err := os.Stat(filepath.Join(custom, "My Scan.pdf")); err != nil {
		t.Errorf("expected saved file in custom folder: %v", err)
	}
}

func TestBrowseListsSubfoldersAndNavigates(t *testing.T) {
	env := makeEnv(t)
	subA := filepath.Join(env.folder, "Sub A")
	subB := filepath.Join(env.folder, "Sub B")
	if err := os.Mkdir(subA, 0o755); err != nil {
		t.Fatalf("mkdir Sub A: %v", err)
	}
	if err := os.Mkdir(subB, 0o755); err != nil {
		t.Fatalf("mkdir Sub B: %v", err)
	}
	if err := os.WriteFile(filepath.Join(env.folder, "file.pdf"), []byte("%PDF"), 0o644); err != nil {
		t.Fatalf("write file: %v", err)
	}
	client := env.client()
	client.openForm()

	query := url.Values{"path": {env.folder}}.Encode()
	response := client.request(http.MethodGet, "/browse?"+query, nil)
	assertEqual(t, response.status, http.StatusOK, "browse status")
	if !strings.HasPrefix(response.contentType, "text/html") {
		t.Errorf("content type: %s", response.contentType)
	}
	assertContains(t, response.body,
		"Sub A/",
		"Sub B/",
		fmt.Sprintf(`data-path="%s"`, env.folder),
		"Select this folder",
		"Windows Scans",
		">Up<",
	)
	assertAbsent(t, response.body, "file.pdf")

	query = url.Values{"path": {subA}}.Encode()
	response = client.request(http.MethodGet, "/browse?"+query, nil)
	assertContains(t, response.body, "No subfolders.", fmt.Sprintf(`data-path="%s"`, subA))

	query = url.Values{"folder": {subB}}.Encode()
	response = client.request(http.MethodGet, "/browse?"+query, nil)
	assertContains(t, response.body, fmt.Sprintf(`data-path="%s"`, subB))
}

func TestBrowseRejectsOutsideFolderAndRootHasNoUp(t *testing.T) {
	env := makeEnv(t)
	client := env.client()
	client.openForm()
	query := url.Values{"path": {"/etc"}}.Encode()
	response := client.request(http.MethodGet, "/browse?"+query, nil)
	assertContains(t, response.body, fmt.Sprintf(`data-path="%s"`, env.folder))
	assertAbsent(t, response.body, `data-path="/etc"`)

	query = url.Values{"path": {env.tmp}}.Encode()
	response = client.request(http.MethodGet, "/browse?"+query, nil)
	assertContains(t, response.body, `data-path="`)
	assertAbsent(t, response.body, ">Up<")
}

func TestPWAManifestIconsAndServiceWorkerServed(t *testing.T) {
	env := makeEnv(t)
	client := env.client()
	response := client.raw(http.MethodGet, "/manifest.webmanifest")
	assertEqual(t, response.status, http.StatusOK, "manifest status")
	if !strings.HasPrefix(response.contentType, "application/manifest+json") {
		t.Errorf("manifest content type: %s", response.contentType)
	}
	var manifest struct {
		ShortName string `json:"short_name"`
		Display   string `json:"display"`
		StartURL  string `json:"start_url"`
		Icons     []struct {
			Src   string `json:"src"`
			Sizes string `json:"sizes"`
		} `json:"icons"`
	}
	if err := json.Unmarshal(response.buffer, &manifest); err != nil {
		t.Fatalf("parse manifest: %v", err)
	}
	assertEqual(t, manifest.ShortName, "Scanbox", "short_name")
	assertEqual(t, manifest.Display, "standalone", "display")
	assertEqual(t, manifest.StartURL, "/", "start_url")
	sizes := map[string]bool{}
	for _, icon := range manifest.Icons {
		sizes[icon.Sizes] = true
	}
	if !sizes["192x192"] || !sizes["512x512"] {
		t.Errorf("manifest icon sizes: %v", sizes)
	}
	pngSignature := []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a}
	for _, icon := range manifest.Icons {
		iconResponse := client.raw(http.MethodGet, icon.Src)
		assertEqual(t, iconResponse.status, http.StatusOK, "icon status")
		assertEqual(t, iconResponse.contentType, "image/png", "icon content type")
		if len(iconResponse.buffer) < 8 || !bytes.Equal(iconResponse.buffer[:8], pngSignature) {
			t.Errorf("icon %s missing PNG signature", icon.Src)
		}
	}

	response = client.raw(http.MethodGet, "/sw.js")
	assertEqual(t, response.status, http.StatusOK, "sw status")
	assertContains(t, response.contentType, "javascript")
	assertContains(t, response.body, "fetch")
}

func TestStaticFilesServedAndTraversalBlocked(t *testing.T) {
	env := makeEnv(t)
	client := env.client()
	response := client.raw(http.MethodGet, "/static/pico.min.css")
	assertEqual(t, response.status, http.StatusOK, "css status")
	if !strings.HasPrefix(response.contentType, "text/css") {
		t.Errorf("css content type: %s", response.contentType)
	}
	if len(response.buffer) <= 1000 {
		t.Errorf("pico.min.css too small: %d bytes", len(response.buffer))
	}

	response = client.raw(http.MethodGet, "/static/htmx.min.js")
	assertEqual(t, response.status, http.StatusOK, "js status")
	assertContains(t, response.contentType, "javascript")

	status := rawHTTPGet(t, env.baseURL, "/static/../app.py")
	assertEqual(t, status, http.StatusNotFound, "traversal status")
}

func rawHTTPGet(t *testing.T, baseURL, rawPath string) int {
	t.Helper()
	parsed, err := url.Parse(baseURL)
	if err != nil {
		t.Fatalf("parse base url: %v", err)
	}
	conn, err := net.Dial("tcp", parsed.Host)
	if err != nil {
		t.Fatalf("dial server: %v", err)
	}
	defer conn.Close()
	if _, err := fmt.Fprintf(conn, "GET %s HTTP/1.1\r\nHost: %s\r\nConnection: close\r\n\r\n", rawPath, parsed.Host); err != nil {
		t.Fatalf("write request: %v", err)
	}
	response, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, response.Body)
	return response.StatusCode
}

func TestInstanceEndpointReturnsNameAndPID(t *testing.T) {
	env := makeEnv(t)
	client := env.client()
	response := client.raw(http.MethodGet, "/api/instance")
	assertEqual(t, response.status, http.StatusOK, "status")
	if !strings.HasPrefix(response.contentType, "application/json") {
		t.Errorf("content type: %s", response.contentType)
	}
	var data struct {
		Name string `json:"name"`
		PID  int    `json:"pid"`
	}
	if err := json.Unmarshal(response.buffer, &data); err != nil {
		t.Fatalf("parse instance: %v", err)
	}
	assertEqual(t, data.Name, "Scanbox", "name")
	assertEqual(t, data.PID, os.Getpid(), "pid")
}

func TestUnknownPathsReturn404(t *testing.T) {
	env := makeEnv(t)
	client := env.client()
	assertEqual(t, client.request(http.MethodGet, "/nope", nil).status, http.StatusNotFound, "GET /nope")
	assertEqual(t, client.request(http.MethodPost, "/nope", nil).status, http.StatusNotFound, "POST /nope")
	assertEqual(t, client.request(http.MethodPost, "/save", makeScanForm(env.folder, nil)).status, http.StatusNotFound, "POST /save")
}

func TestCapabilitiesCacheHonorsTTL(t *testing.T) {
	env := makeEnv(t)
	env.server.capabilityTTL = -1
	client := env.client()
	query := url.Values{"scanner": {firstScanner}}.Encode()
	client.request(http.MethodGet, "/options?"+query, nil)
	assertEqual(t, env.first.capabilityCallCount(), 1, "first fetch")
	client.request(http.MethodGet, "/options?"+query, nil)
	assertEqual(t, env.first.capabilityCallCount(), 2, "expired entry refetched")
	index := client.openForm()
	if !strings.Contains(index.body, `hx-trigger="load"`) {
		t.Error("expired cache should fall back to load trigger")
	}
}

func TestIndexWithoutScannersUsesFallbackWithoutLoadHook(t *testing.T) {
	env := makeEnv(t, func(cfg *config.Config) {
		cfg.Scanners = nil
		cfg.ScannerURL = ""
	})
	client := env.client()
	response := client.openForm()
	assertEqual(t, response.status, http.StatusOK, "status")
	assertAbsent(t, response.body, `hx-trigger="load"`)
	options := client.request(http.MethodGet, "/options", nil)
	assertEqual(t, options.status, http.StatusOK, "options status")
	assertAbsent(t, options.body, `hx-trigger="load"`)
	assertStringsEqual(t, selectValues(t, options.body, "dpi"), []string{"100", "200", "300", "600"}, "fallback dpi")
}

func TestDisplayPathConversion(t *testing.T) {
	cases := map[string]string{
		"/mnt/c":              `C:\`,
		"/mnt/c/Users/Scan":   `C:\Users\Scan`,
		"/home/user/scans":    "/home/user/scans",
		"/mnt/cd/not-windows": "/mnt/cd/not-windows",
	}
	for input, want := range cases {
		assertEqual(t, displayPath(input), want, "displayPath("+input+")")
	}
}
