package scanner_test

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mfenderov/scanbox/scanner"
)

const (
	scanNamespace    = "http://schemas.hp.com/imaging/escl/2011/05/03"
	pwgNamespace     = "http://www.pwg.org/schemas/2010/12/sm"
	jobPath          = "/eSCL/ScanJobs/job-1"
	capabilitiesPath = "/eSCL/ScannerCapabilities"
)

var jpegBytes = append(append([]byte{0xff, 0xd8, 0xff, 0xe0}, []byte("fake-jpeg-data")...), 0xff, 0xd9)

const syntheticCapsXML = `<?xml version="1.0" encoding="UTF-8"?>
<ScannerCapabilities>
  <MakeAndModel>Generic Scanner</MakeAndModel>
  <Platen>
    <PlatenInputCaps>
      <MinWidth>8</MinWidth>
      <MaxWidth>2550</MaxWidth>
      <MinHeight>8</MinHeight>
      <MaxHeight>3508</MaxHeight>
      <SettingProfiles>
        <SettingProfile>
          <ColorModes>
            <ColorMode>RGB24</ColorMode>
            <ColorMode>Grayscale8</ColorMode>
          </ColorModes>
          <SupportedResolutions>
            <DiscreteResolutions>
              <DiscreteResolution>
                <XResolution>300</XResolution>
                <YResolution>300</YResolution>
              </DiscreteResolution>
              <DiscreteResolution>
                <XResolution>600</XResolution>
                <YResolution>600</YResolution>
              </DiscreteResolution>
            </DiscreteResolutions>
          </SupportedResolutions>
        </SettingProfile>
      </SettingProfiles>
    </PlatenInputCaps>
  </Platen>
  <Adf>
    <AdfSimplexInputCaps>
      <MinWidth>10</MinWidth>
      <MaxWidth>2400</MaxWidth>
      <MinHeight>10</MinHeight>
      <MaxHeight>3000</MaxHeight>
      <SettingProfiles>
        <SettingProfile>
          <ColorModes>
            <ColorMode>Grayscale8</ColorMode>
            <ColorMode>BlackAndWhite1</ColorMode>
          </ColorModes>
          <SupportedResolutions>
            <DiscreteResolutions>
              <DiscreteResolution>
                <XResolution>200</XResolution>
                <YResolution>200</YResolution>
              </DiscreteResolution>
              <DiscreteResolution>
                <XResolution>300</XResolution>
                <YResolution>300</YResolution>
              </DiscreteResolution>
            </DiscreteResolutions>
          </SupportedResolutions>
        </SettingProfile>
      </SettingProfiles>
    </AdfSimplexInputCaps>
    <AdfDuplexInputCaps>
      <MinWidth>50</MinWidth>
      <MaxWidth>2000</MaxWidth>
      <MinHeight>50</MinHeight>
      <MaxHeight>2800</MaxHeight>
      <SettingProfiles>
        <SettingProfile>
          <ColorModes>
            <ColorMode>BlackAndWhite1</ColorMode>
          </ColorModes>
          <SupportedResolutions>
            <DiscreteResolutions>
              <DiscreteResolution>
                <XResolution>150</XResolution>
                <YResolution>150</YResolution>
              </DiscreteResolution>
              <DiscreteResolution>
                <XResolution>400</XResolution>
                <YResolution>600</YResolution>
              </DiscreteResolution>
            </DiscreteResolutions>
          </SupportedResolutions>
        </SettingProfile>
      </SettingProfiles>
    </AdfDuplexInputCaps>
  </Adf>
  <SupportedIntents>
    <Intent>Document</Intent>
    <Intent>Photo</Intent>
  </SupportedIntents>
</ScannerCapabilities>
`

type recordedRequest struct {
	method      string
	path        string
	contentType string
	body        []byte
}

type fakeResponse struct {
	status  int
	body    []byte
	headers map[string]string
	delay   time.Duration
}

type fakeState struct {
	mu                 sync.Mutex
	postStatus         int
	postSequence       []int
	postLocation       *string
	documentStatus     int
	documentBody       []byte
	deleteStatus       int
	capabilitiesStatus int
	capabilitiesBody   []byte
	delay              time.Duration
	requests           []recordedRequest
}

func newFakeState() *fakeState {
	return &fakeState{
		postStatus:         http.StatusCreated,
		documentStatus:     http.StatusOK,
		documentBody:       jpegBytes,
		deleteStatus:       http.StatusOK,
		capabilitiesStatus: http.StatusOK,
	}
}

func (s *fakeState) handleRequest(method, path, host, contentType string, body []byte) fakeResponse {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = append(s.requests, recordedRequest{
		method:      method,
		path:        path,
		contentType: contentType,
		body:        body,
	})
	response := s.responseFor(method, path, host)
	response.delay = s.delay
	return response
}

func (s *fakeState) responseFor(method, path, host string) fakeResponse {
	switch method {
	case http.MethodPost:
		return s.postResponse(host)
	case http.MethodGet:
		if path == capabilitiesPath {
			return fakeResponse{
				status:  s.capabilitiesStatus,
				body:    s.capabilitiesBody,
				headers: map[string]string{"Content-Type": "application/xml"},
			}
		}
		return fakeResponse{
			status:  s.documentStatus,
			body:    s.documentBody,
			headers: map[string]string{"Content-Type": "image/jpeg"},
		}
	case http.MethodDelete:
		return fakeResponse{status: s.deleteStatus}
	default:
		return fakeResponse{status: http.StatusNotFound, body: []byte("not found")}
	}
}

func (s *fakeState) postResponse(host string) fakeResponse {
	status := s.postStatus
	if len(s.postSequence) > 0 {
		status, s.postSequence = s.postSequence[0], s.postSequence[1:]
	}
	if status != http.StatusCreated {
		return fakeResponse{status: status, body: []byte("error")}
	}
	location := fmt.Sprintf("http://%s%s", host, jobPath)
	if s.postLocation != nil {
		location = *s.postLocation
	}
	headers := map[string]string{}
	if location != "" {
		headers["Location"] = location
	}
	return fakeResponse{status: status, headers: headers}
}

func (s *fakeState) setPostLocation(location string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.postLocation = &location
}

func (s *fakeState) resetRequests() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = nil
}

func (s *fakeState) requestsOf(method string) []recordedRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	matches := make([]recordedRequest, 0)
	for _, request := range s.requests {
		if request.method == method {
			matches = append(matches, request)
		}
	}
	return matches
}

func (s *fakeState) methods() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	methods := make([]string, 0, len(s.requests))
	for _, request := range s.requests {
		methods = append(methods, request.method)
	}
	return methods
}

type fakeServer struct {
	state   *fakeState
	baseURL string
}

func startFakeServer(t *testing.T, configure func(*fakeState)) *fakeServer {
	t.Helper()
	state := newFakeState()
	if configure != nil {
		configure(state)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		response := state.handleRequest(r.Method, r.URL.Path, r.Host, r.Header.Get("Content-Type"), body)
		if !sleepWithContext(r.Context(), response.delay) {
			return
		}
		for name, value := range response.headers {
			w.Header().Set(name, value)
		}
		w.WriteHeader(response.status)
		if len(response.body) > 0 {
			_, _ = w.Write(response.body)
		}
	}))
	t.Cleanup(server.Close)
	return &fakeServer{state: state, baseURL: server.URL + "/eSCL"}
}

func sleepWithContext(ctx context.Context, delay time.Duration) bool {
	if delay <= 0 {
		return true
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	}
}

func singleRequest(t *testing.T, state *fakeState, method string) recordedRequest {
	t.Helper()
	matches := state.requestsOf(method)
	if len(matches) != 1 {
		t.Fatalf("expected one %s request, got %d", method, len(matches))
	}
	return matches[0]
}

func requireScanError(t *testing.T, err error, patterns ...string) *scanner.ScanError {
	t.Helper()
	if err == nil {
		t.Fatal("expected ScanError, got nil")
	}
	var scanErr *scanner.ScanError
	if !errors.As(err, &scanErr) {
		t.Fatalf("expected ScanError, got %T: %v", err, err)
	}
	for _, pattern := range patterns {
		if !strings.Contains(scanErr.Message, pattern) {
			t.Fatalf("expected ScanError message %q to contain %q", scanErr.Message, pattern)
		}
	}
	return scanErr
}

func requireValidationError(t *testing.T, err error, pattern string) {
	t.Helper()
	if err == nil {
		t.Fatal("expected validation error, got nil")
	}
	var scanErr *scanner.ScanError
	if errors.As(err, &scanErr) {
		t.Fatalf("expected plain validation error, got ScanError: %v", err)
	}
	if !strings.Contains(err.Error(), pattern) {
		t.Fatalf("expected error %q to contain %q", err.Error(), pattern)
	}
}

func unusedPort(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if err := listener.Close(); err != nil {
		t.Fatalf("close listener: %v", err)
	}
	return port
}

type parsedScanSettings struct {
	XMLName           xml.Name `xml:"ScanSettings"`
	Version           string   `xml:"Version"`
	Intent            string   `xml:"Intent"`
	InputSource       string   `xml:"InputSource"`
	ColorMode         string   `xml:"ColorMode"`
	XResolution       string   `xml:"XResolution"`
	YResolution       string   `xml:"YResolution"`
	DocumentFormat    string   `xml:"DocumentFormat"`
	DocumentFormatExt string   `xml:"DocumentFormatExt"`
	CompressionFactor string   `xml:"CompressionFactor"`
	ScanRegions       struct {
		ScanRegion struct {
			Height  string `xml:"Height"`
			Width   string `xml:"Width"`
			XOffset string `xml:"XOffset"`
			YOffset string `xml:"YOffset"`
		} `xml:"ScanRegion"`
	} `xml:"ScanRegions"`
}

func parseSettingsXML(t *testing.T, body []byte) parsedScanSettings {
	t.Helper()
	text := string(body)
	rootTag := fmt.Sprintf(
		`<scan:ScanSettings xmlns:scan="%s" xmlns:pwg="%s">`,
		scanNamespace, pwgNamespace,
	)
	if !strings.Contains(text, rootTag) {
		t.Fatalf("XML missing expected root tag %q:\n%s", rootTag, text)
	}
	var parsed parsedScanSettings
	if err := xml.Unmarshal(body, &parsed); err != nil {
		t.Fatalf("invalid settings XML: %v\n%s", err, text)
	}
	if parsed.XMLName.Local != "ScanSettings" {
		t.Fatalf("unexpected root element %q", parsed.XMLName.Local)
	}
	return parsed
}

func TestConstants(t *testing.T) {
	if scanner.A4Width != 2480 {
		t.Fatalf("A4Width = %d, want 2480", scanner.A4Width)
	}
	if scanner.A4Height != 3508 {
		t.Fatalf("A4Height = %d, want 3508", scanner.A4Height)
	}
	if scanner.BusyRetrySeconds != 15 {
		t.Fatalf("BusyRetrySeconds = %d, want 15", scanner.BusyRetrySeconds)
	}
	if scanner.BusyRetryDelay != 250*time.Millisecond {
		t.Fatalf("BusyRetryDelay = %v, want 250ms", scanner.BusyRetryDelay)
	}
}

func TestDefaultScanSettings(t *testing.T) {
	want := scanner.ScanSettings{
		Resolution:  300,
		ColorMode:   "RGB24",
		PageWidth:   scanner.A4Width,
		PageHeight:  scanner.A4Height,
		Compression: 25,
		Intent:      "Document",
		InputSource: "Platen",
	}
	if got := scanner.DefaultScanSettings(); got != want {
		t.Fatalf("DefaultScanSettings() = %+v, want %+v", got, want)
	}
}

func TestScanDefaultXMLShape(t *testing.T) {
	server := startFakeServer(t, nil)
	client := scanner.NewEscLScanner(server.baseURL, scanner.Options{})

	data, err := client.Scan(scanner.DefaultScanSettings())
	if err != nil {
		t.Fatalf("Scan returned error: %v", err)
	}
	if !slices.Equal(data, jpegBytes) {
		t.Fatalf("Scan data mismatch: got %x, want %x", data, jpegBytes)
	}

	post := singleRequest(t, server.state, http.MethodPost)
	if post.path != "/eSCL/ScanJobs" {
		t.Fatalf("POST path = %q, want /eSCL/ScanJobs", post.path)
	}
	if !strings.HasPrefix(post.contentType, "text/xml") {
		t.Fatalf("POST Content-Type = %q, want text/xml", post.contentType)
	}
	wantXML := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<scan:ScanSettings xmlns:scan="%s" xmlns:pwg="%s">
  <pwg:Version>2.6</pwg:Version>
  <scan:Intent>Document</scan:Intent>
  <pwg:ScanRegions>
    <pwg:ScanRegion>
      <pwg:Height>3508</pwg:Height>
      <pwg:Width>2480</pwg:Width>
      <pwg:XOffset>0</pwg:XOffset>
      <pwg:YOffset>0</pwg:YOffset>
    </pwg:ScanRegion>
  </pwg:ScanRegions>
  <pwg:InputSource>Platen</pwg:InputSource>
  <scan:ColorMode>RGB24</scan:ColorMode>
  <scan:XResolution>300</scan:XResolution>
  <scan:YResolution>300</scan:YResolution>
  <pwg:DocumentFormat>image/jpeg</pwg:DocumentFormat>
  <scan:DocumentFormatExt>image/jpeg</scan:DocumentFormatExt>
  <scan:CompressionFactor>25</scan:CompressionFactor>
</scan:ScanSettings>
`, scanNamespace, pwgNamespace)
	if string(post.body) != wantXML {
		t.Fatalf("POST body mismatch:\n got:\n%s\nwant:\n%s", post.body, wantXML)
	}
}

func TestScanPostsCustomSettingsXML(t *testing.T) {
	server := startFakeServer(t, nil)
	client := scanner.NewEscLScanner(server.baseURL, scanner.Options{})
	settings := scanner.DefaultScanSettings()
	settings.Resolution = 600
	settings.ColorMode = "Grayscale8"
	settings.PageWidth = 1200
	settings.PageHeight = 1600
	settings.Compression = 40

	if _, err := client.Scan(settings); err != nil {
		t.Fatalf("Scan returned error: %v", err)
	}
	root := parseSettingsXML(t, singleRequest(t, server.state, http.MethodPost).body)
	if root.Version != "2.6" || root.Intent != "Document" || root.InputSource != "Platen" {
		t.Fatalf("unexpected root fields: %+v", root)
	}
	if root.ColorMode != "Grayscale8" || root.XResolution != "600" || root.YResolution != "600" {
		t.Fatalf("unexpected resolution/colour: %+v", root)
	}
	if root.DocumentFormat != "image/jpeg" || root.DocumentFormatExt != "image/jpeg" {
		t.Fatalf("unexpected document formats: %+v", root)
	}
	if root.CompressionFactor != "40" {
		t.Fatalf("CompressionFactor = %q, want 40", root.CompressionFactor)
	}
	region := root.ScanRegions.ScanRegion
	if region.Width != "1200" || region.Height != "1600" || region.XOffset != "0" || region.YOffset != "0" {
		t.Fatalf("unexpected scan region: %+v", region)
	}
}

func TestScanCustomResolutionIsAccepted(t *testing.T) {
	server := startFakeServer(t, nil)
	client := scanner.NewEscLScanner(server.baseURL, scanner.Options{})
	settings := scanner.DefaultScanSettings()
	settings.Resolution = 425

	if _, err := client.Scan(settings); err != nil {
		t.Fatalf("Scan returned error: %v", err)
	}
	root := parseSettingsXML(t, singleRequest(t, server.state, http.MethodPost).body)
	if root.XResolution != "425" || root.YResolution != "425" {
		t.Fatalf("resolutions = %s/%s, want 425/425", root.XResolution, root.YResolution)
	}
}

func TestScanCustomIntentAndInputSource(t *testing.T) {
	server := startFakeServer(t, nil)
	client := scanner.NewEscLScanner(server.baseURL, scanner.Options{})
	settings := scanner.DefaultScanSettings()
	settings.Intent = "Photo"
	settings.InputSource = "Feeder"

	if _, err := client.Scan(settings); err != nil {
		t.Fatalf("Scan returned error: %v", err)
	}
	root := parseSettingsXML(t, singleRequest(t, server.state, http.MethodPost).body)
	if root.Intent != "Photo" || root.InputSource != "Feeder" {
		t.Fatalf("intent/source = %q/%q, want Photo/Feeder", root.Intent, root.InputSource)
	}
}

func TestScanEscapesSettingsValues(t *testing.T) {
	server := startFakeServer(t, nil)
	client := scanner.NewEscLScanner(server.baseURL, scanner.Options{})
	settings := scanner.DefaultScanSettings()
	settings.Intent = `Photo & "Scan" <fast>`
	settings.ColorMode = "RGB<24>&"
	settings.InputSource = `Platen & "ADF"`

	if _, err := client.Scan(settings); err != nil {
		t.Fatalf("Scan returned error: %v", err)
	}
	post := singleRequest(t, server.state, http.MethodPost)
	if !strings.Contains(string(post.body), "&amp;") {
		t.Fatalf("expected escaped ampersand in %s", post.body)
	}
	root := parseSettingsXML(t, post.body)
	if root.Intent != settings.Intent {
		t.Fatalf("Intent = %q, want %q", root.Intent, settings.Intent)
	}
	if root.ColorMode != settings.ColorMode {
		t.Fatalf("ColorMode = %q, want %q", root.ColorMode, settings.ColorMode)
	}
	if root.InputSource != settings.InputSource {
		t.Fatalf("InputSource = %q, want %q", root.InputSource, settings.InputSource)
	}
}

func TestScanFetchesDocumentAndDeletesJob(t *testing.T) {
	server := startFakeServer(t, nil)
	client := scanner.NewEscLScanner(server.baseURL, scanner.Options{})

	data, err := client.Scan(scanner.DefaultScanSettings())
	if err != nil {
		t.Fatalf("Scan returned error: %v", err)
	}
	if !slices.Equal(data, jpegBytes) {
		t.Fatalf("Scan data mismatch: got %x, want %x", data, jpegBytes)
	}
	if got := singleRequest(t, server.state, http.MethodGet).path; got != jobPath+"/NextDocument" {
		t.Fatalf("GET path = %q, want %q", got, jobPath+"/NextDocument")
	}
	if got := singleRequest(t, server.state, http.MethodDelete).path; got != jobPath {
		t.Fatalf("DELETE path = %q, want %q", got, jobPath)
	}
	wantMethods := []string{http.MethodPost, http.MethodGet, http.MethodDelete}
	if got := server.state.methods(); !slices.Equal(got, wantMethods) {
		t.Fatalf("request methods = %v, want %v", got, wantMethods)
	}
}

func TestScanBaseURLWithTrailingSlashWorks(t *testing.T) {
	server := startFakeServer(t, nil)
	client := scanner.NewEscLScanner(server.baseURL+"/", scanner.Options{})

	data, err := client.Scan(scanner.DefaultScanSettings())
	if err != nil {
		t.Fatalf("Scan returned error: %v", err)
	}
	if !slices.Equal(data, jpegBytes) {
		t.Fatalf("Scan data mismatch: got %x, want %x", data, jpegBytes)
	}
	if got := singleRequest(t, server.state, http.MethodPost).path; got != "/eSCL/ScanJobs" {
		t.Fatalf("POST path = %q, want /eSCL/ScanJobs", got)
	}
	if got := singleRequest(t, server.state, http.MethodGet).path; got != jobPath+"/NextDocument" {
		t.Fatalf("GET path = %q, want %q", got, jobPath+"/NextDocument")
	}
}

func TestScanResolvesRelativeAndAbsoluteLocation(t *testing.T) {
	server := startFakeServer(t, nil)
	client := scanner.NewEscLScanner(server.baseURL, scanner.Options{})
	locations := []string{jobPath, "ScanJobs/job-1", "/eSCL/ScanJobs/job-1"}

	for _, location := range locations {
		server.state.setPostLocation(location)
		server.state.resetRequests()

		data, err := client.Scan(scanner.DefaultScanSettings())
		if err != nil {
			t.Fatalf("location %q: Scan returned error: %v", location, err)
		}
		if !slices.Equal(data, jpegBytes) {
			t.Fatalf("location %q: data mismatch", location)
		}
		if got := singleRequest(t, server.state, http.MethodGet).path; got != jobPath+"/NextDocument" {
			t.Fatalf("location %q: GET path = %q", location, got)
		}
		if got := singleRequest(t, server.state, http.MethodDelete).path; got != jobPath {
			t.Fatalf("location %q: DELETE path = %q", location, got)
		}
	}
}

func TestScanIgnoresDeleteFailure(t *testing.T) {
	server := startFakeServer(t, func(state *fakeState) {
		state.deleteStatus = http.StatusInternalServerError
	})
	client := scanner.NewEscLScanner(server.baseURL, scanner.Options{})

	data, err := client.Scan(scanner.DefaultScanSettings())
	if err != nil {
		t.Fatalf("Scan returned error: %v", err)
	}
	if !slices.Equal(data, jpegBytes) {
		t.Fatalf("Scan data mismatch")
	}
	if count := len(server.state.requestsOf(http.MethodDelete)); count != 1 {
		t.Fatalf("DELETE request count = %d, want 1", count)
	}
}

func TestScanPOSTHTTPError(t *testing.T) {
	server := startFakeServer(t, func(state *fakeState) {
		state.postStatus = http.StatusInternalServerError
	})
	client := scanner.NewEscLScanner(server.baseURL, scanner.Options{})

	_, err := client.Scan(scanner.DefaultScanSettings())
	requireScanError(t, err, "500")
	if len(server.state.requestsOf(http.MethodGet)) != 0 {
		t.Fatal("expected no GET request after POST failure")
	}
	if len(server.state.requestsOf(http.MethodDelete)) != 0 {
		t.Fatal("expected no DELETE request after POST failure")
	}
}

func TestScanPOSTUnexpectedStatus(t *testing.T) {
	server := startFakeServer(t, func(state *fakeState) {
		state.postStatus = http.StatusOK
	})
	client := scanner.NewEscLScanner(server.baseURL, scanner.Options{})

	_, err := client.Scan(scanner.DefaultScanSettings())
	requireScanError(t, err, "201")
}

func TestScanMissingLocation(t *testing.T) {
	server := startFakeServer(t, func(state *fakeState) {
		location := ""
		state.postLocation = &location
	})
	client := scanner.NewEscLScanner(server.baseURL, scanner.Options{})

	_, err := client.Scan(scanner.DefaultScanSettings())
	requireScanError(t, err, "Location")
	if len(server.state.requestsOf(http.MethodGet)) != 0 {
		t.Fatal("expected no GET request without Location")
	}
	if len(server.state.requestsOf(http.MethodDelete)) != 0 {
		t.Fatal("expected no DELETE request without Location")
	}
}

func TestScanInvalidLocationHeader(t *testing.T) {
	server := startFakeServer(t, func(state *fakeState) {
		location := "http://[::1"
		state.postLocation = &location
	})
	client := scanner.NewEscLScanner(server.baseURL, scanner.Options{})

	_, err := client.Scan(scanner.DefaultScanSettings())
	requireScanError(t, err, "invalid Location header")
}

func TestScanNextDocumentHTTPErrorDeletesJob(t *testing.T) {
	server := startFakeServer(t, func(state *fakeState) {
		state.documentStatus = http.StatusInternalServerError
	})
	client := scanner.NewEscLScanner(server.baseURL, scanner.Options{})

	_, err := client.Scan(scanner.DefaultScanSettings())
	requireScanError(t, err, "500")
	if got := singleRequest(t, server.state, http.MethodDelete).path; got != jobPath {
		t.Fatalf("DELETE path = %q, want %q", got, jobPath)
	}
}

func TestScanConnectionRefused(t *testing.T) {
	port := unusedPort(t)
	client := scanner.NewEscLScanner(
		fmt.Sprintf("http://127.0.0.1:%d/eSCL", port),
		scanner.Options{Timeout: 5 * time.Second},
	)

	_, err := client.Scan(scanner.DefaultScanSettings())
	requireScanError(t, err, "Scan job creation failed")
}

func TestScanMalformedBaseURL(t *testing.T) {
	client := scanner.NewEscLScanner("scanner.local/eSCL", scanner.Options{Timeout: 5 * time.Second})

	_, err := client.Scan(scanner.DefaultScanSettings())
	requireScanError(t, err)
}

func TestScanRejectsInvalidNumericSettings(t *testing.T) {
	server := startFakeServer(t, nil)
	client := scanner.NewEscLScanner(server.baseURL, scanner.Options{})

	cases := []struct {
		name   string
		modify func(*scanner.ScanSettings)
		field  string
	}{
		{"resolution zero", func(s *scanner.ScanSettings) { s.Resolution = 0 }, "resolution"},
		{"resolution negative", func(s *scanner.ScanSettings) { s.Resolution = -1 }, "resolution"},
		{"pageWidth zero", func(s *scanner.ScanSettings) { s.PageWidth = 0 }, "pageWidth"},
		{"pageWidth negative", func(s *scanner.ScanSettings) { s.PageWidth = -1 }, "pageWidth"},
		{"pageHeight zero", func(s *scanner.ScanSettings) { s.PageHeight = 0 }, "pageHeight"},
		{"pageHeight negative", func(s *scanner.ScanSettings) { s.PageHeight = -1 }, "pageHeight"},
		{"compression zero", func(s *scanner.ScanSettings) { s.Compression = 0 }, "compression"},
		{"compression negative", func(s *scanner.ScanSettings) { s.Compression = -1 }, "compression"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			settings := scanner.DefaultScanSettings()
			tc.modify(&settings)
			_, err := client.Scan(settings)
			requireValidationError(t, err, tc.field+" must be a positive integer")
		})
	}
	if len(server.state.requestsOf(http.MethodPost)) != 0 {
		t.Fatal("expected no requests for invalid settings")
	}
}

func TestScanRejectsEmptyTextSettings(t *testing.T) {
	server := startFakeServer(t, nil)
	client := scanner.NewEscLScanner(server.baseURL, scanner.Options{})

	cases := []struct {
		name   string
		modify func(*scanner.ScanSettings)
		field  string
	}{
		{"colorMode empty", func(s *scanner.ScanSettings) { s.ColorMode = "" }, "colorMode"},
		{"colorMode spaces", func(s *scanner.ScanSettings) { s.ColorMode = "   " }, "colorMode"},
		{"intent empty", func(s *scanner.ScanSettings) { s.Intent = "" }, "intent"},
		{"intent spaces", func(s *scanner.ScanSettings) { s.Intent = "   " }, "intent"},
		{"inputSource empty", func(s *scanner.ScanSettings) { s.InputSource = "" }, "inputSource"},
		{"inputSource spaces", func(s *scanner.ScanSettings) { s.InputSource = "   " }, "inputSource"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			settings := scanner.DefaultScanSettings()
			tc.modify(&settings)
			_, err := client.Scan(settings)
			requireValidationError(t, err, tc.field+" must be a non-empty string")
		})
	}
	if len(server.state.requestsOf(http.MethodPost)) != 0 {
		t.Fatal("expected no requests for invalid settings")
	}
}

func TestScanRetriesWhileBusy(t *testing.T) {
	server := startFakeServer(t, func(state *fakeState) {
		state.postSequence = []int{http.StatusServiceUnavailable, http.StatusServiceUnavailable}
	})
	client := scanner.NewEscLScanner(server.baseURL, scanner.Options{
		BusyRetry:      2 * time.Second,
		BusyRetryDelay: 5 * time.Millisecond,
	})

	data, err := client.Scan(scanner.DefaultScanSettings())
	if err != nil {
		t.Fatalf("Scan returned error: %v", err)
	}
	if !slices.Equal(data, jpegBytes) {
		t.Fatalf("Scan data mismatch")
	}
	if count := len(server.state.requestsOf(http.MethodPost)); count != 3 {
		t.Fatalf("POST request count = %d, want 3", count)
	}
}

func TestScan503UntilRetryTimeout(t *testing.T) {
	server := startFakeServer(t, func(state *fakeState) {
		state.postStatus = http.StatusServiceUnavailable
	})
	client := scanner.NewEscLScanner(server.baseURL, scanner.Options{
		BusyRetry:      30 * time.Millisecond,
		BusyRetryDelay: 10 * time.Millisecond,
	})

	_, err := client.Scan(scanner.DefaultScanSettings())
	requireScanError(t, err, "503")
	if count := len(server.state.requestsOf(http.MethodPost)); count < 2 {
		t.Fatalf("POST request count = %d, want at least 2", count)
	}
}

func TestScanTimeout(t *testing.T) {
	server := startFakeServer(t, func(state *fakeState) {
		state.delay = 200 * time.Millisecond
	})
	client := scanner.NewEscLScanner(server.baseURL, scanner.Options{Timeout: 40 * time.Millisecond})

	_, err := client.Scan(scanner.DefaultScanSettings())
	requireScanError(t, err, "Scan job creation failed")
	if count := len(server.state.requestsOf(http.MethodPost)); count != 1 {
		t.Fatalf("POST request count = %d, want 1", count)
	}
}

func TestCapabilitiesParsesRealHPXML(t *testing.T) {
	hpXML, err := os.ReadFile("testdata/hp-caps.xml")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	server := startFakeServer(t, func(state *fakeState) {
		state.capabilitiesBody = hpXML
	})
	client := scanner.NewEscLScanner(server.baseURL, scanner.Options{})

	caps, err := client.Capabilities()
	if err != nil {
		t.Fatalf("Capabilities returned error: %v", err)
	}
	if caps.MakeAndModel != "DeskJet 2700 All-in-One Printer series" {
		t.Fatalf("MakeAndModel = %q", caps.MakeAndModel)
	}
	if want := []int{75, 100, 200, 300, 600, 1200}; !slices.Equal(caps.Resolutions, want) {
		t.Fatalf("Resolutions = %v, want %v", caps.Resolutions, want)
	}
	if want := []string{"BlackAndWhite1", "Grayscale8", "RGB24"}; !slices.Equal(caps.ColorModes, want) {
		t.Fatalf("ColorModes = %v, want %v", caps.ColorModes, want)
	}
	if want := []string{"Platen"}; !slices.Equal(caps.InputSources, want) {
		t.Fatalf("InputSources = %v, want %v", caps.InputSources, want)
	}
	if want := []string{"Document", "Photo", "Preview", "TextAndGraphic"}; !slices.Equal(caps.Intents, want) {
		t.Fatalf("Intents = %v, want %v", caps.Intents, want)
	}
	if want := []string{"Photo", "Text", "TextAndPhoto"}; !slices.Equal(caps.ContentTypes, want) {
		t.Fatalf("ContentTypes = %v, want %v", caps.ContentTypes, want)
	}
	if want := []string{"application/octet-stream", "image/jpeg", "application/pdf"}; !slices.Equal(caps.DocumentFormats, want) {
		t.Fatalf("DocumentFormats = %v, want %v", caps.DocumentFormats, want)
	}
	if caps.MinWidth != 8 || caps.MaxWidth != 2550 || caps.MinHeight != 8 || caps.MaxHeight != 3508 {
		t.Fatalf("dimensions = [%d %d %d %d]", caps.MinWidth, caps.MaxWidth, caps.MinHeight, caps.MaxHeight)
	}
	if caps.SupportsDuplex {
		t.Fatal("SupportsDuplex = true, want false")
	}
	if got := singleRequest(t, server.state, http.MethodGet).path; got != capabilitiesPath {
		t.Fatalf("GET path = %q, want %q", got, capabilitiesPath)
	}
}

func TestCapabilitiesParsesPlatenAndADFCaps(t *testing.T) {
	server := startFakeServer(t, func(state *fakeState) {
		state.capabilitiesBody = []byte(syntheticCapsXML)
	})
	client := scanner.NewEscLScanner(server.baseURL+"/", scanner.Options{})

	caps, err := client.Capabilities()
	if err != nil {
		t.Fatalf("Capabilities returned error: %v", err)
	}
	if caps.MakeAndModel != "Generic Scanner" {
		t.Fatalf("MakeAndModel = %q", caps.MakeAndModel)
	}
	if want := []int{150, 200, 300, 600}; !slices.Equal(caps.Resolutions, want) {
		t.Fatalf("Resolutions = %v, want %v", caps.Resolutions, want)
	}
	if want := []string{"RGB24", "Grayscale8", "BlackAndWhite1"}; !slices.Equal(caps.ColorModes, want) {
		t.Fatalf("ColorModes = %v, want %v", caps.ColorModes, want)
	}
	if want := []string{"Platen", "Feeder"}; !slices.Equal(caps.InputSources, want) {
		t.Fatalf("InputSources = %v, want %v", caps.InputSources, want)
	}
	if want := []string{"Document", "Photo"}; !slices.Equal(caps.Intents, want) {
		t.Fatalf("Intents = %v, want %v", caps.Intents, want)
	}
	if caps.MinWidth != 8 || caps.MaxWidth != 2550 || caps.MinHeight != 8 || caps.MaxHeight != 3508 {
		t.Fatalf("dimensions = [%d %d %d %d]", caps.MinWidth, caps.MaxWidth, caps.MinHeight, caps.MaxHeight)
	}
	if !caps.SupportsDuplex {
		t.Fatal("SupportsDuplex = false, want true")
	}
	if got := singleRequest(t, server.state, http.MethodGet).path; got != capabilitiesPath {
		t.Fatalf("GET path = %q, want %q", got, capabilitiesPath)
	}
}

func TestCapabilitiesParsesContentTypesFormatsAndSkipsNonSquareResolutions(t *testing.T) {
	xmlBody := `<?xml version="1.0" encoding="UTF-8"?>
<scan:ScannerCapabilities xmlns:scan="http://schemas.hp.com/imaging/escl/2011/05/03" xmlns:pwg="http://www.pwg.org/schemas/2010/12/sm">
  <pwg:MakeAndModel>Feeder Scanner</pwg:MakeAndModel>
  <scan:Adf>
    <scan:FeederInputCaps>
      <scan:MinWidth>100</scan:MinWidth>
      <scan:MaxWidth>2000</scan:MaxWidth>
      <scan:MinHeight>100</scan:MinHeight>
      <scan:MaxHeight>3000</scan:MaxHeight>
      <scan:SettingProfiles>
        <scan:SettingProfile>
          <scan:ColorModes>
            <scan:ColorMode>RGB24</scan:ColorMode>
            <scan:ColorMode>Grayscale8</scan:ColorMode>
            <scan:ColorMode>RGB24</scan:ColorMode>
          </scan:ColorModes>
          <scan:ContentTypes>
            <pwg:ContentType>Photo</pwg:ContentType>
            <pwg:ContentType>Text</pwg:ContentType>
            <pwg:ContentType>Photo</pwg:ContentType>
          </scan:ContentTypes>
          <scan:DocumentFormats>
            <pwg:DocumentFormat>image/jpeg</pwg:DocumentFormat>
            <scan:DocumentFormatExt>image/jpeg</scan:DocumentFormatExt>
            <scan:DocumentFormatExt>application/pdf</scan:DocumentFormatExt>
          </scan:DocumentFormats>
          <scan:SupportedResolutions>
            <scan:DiscreteResolutions>
              <scan:DiscreteResolution>
                <scan:XResolution>300</scan:XResolution>
                <scan:YResolution>300</scan:YResolution>
              </scan:DiscreteResolution>
              <scan:DiscreteResolution>
                <scan:XResolution>300</scan:XResolution>
                <scan:YResolution>600</scan:YResolution>
              </scan:DiscreteResolution>
              <scan:DiscreteResolution>
                <scan:XResolution>200</scan:XResolution>
              </scan:DiscreteResolution>
              <scan:DiscreteResolution>
                <scan:XResolution>0</scan:XResolution>
                <scan:YResolution>0</scan:YResolution>
              </scan:DiscreteResolution>
              <scan:DiscreteResolution>
                <scan:XResolution>300</scan:XResolution>
                <scan:YResolution>300</scan:YResolution>
              </scan:DiscreteResolution>
            </scan:DiscreteResolutions>
          </scan:SupportedResolutions>
        </scan:SettingProfile>
      </scan:SettingProfiles>
    </scan:FeederInputCaps>
  </scan:Adf>
  <scan:SupportedIntents>
    <scan:Intent>Photo</scan:Intent>
    <scan:Intent>Document</scan:Intent>
    <scan:Intent>Photo</scan:Intent>
  </scan:SupportedIntents>
</scan:ScannerCapabilities>`
	server := startFakeServer(t, func(state *fakeState) {
		state.capabilitiesBody = []byte(xmlBody)
	})
	client := scanner.NewEscLScanner(server.baseURL, scanner.Options{})

	caps, err := client.Capabilities()
	if err != nil {
		t.Fatalf("Capabilities returned error: %v", err)
	}
	if want := []int{200, 300}; !slices.Equal(caps.Resolutions, want) {
		t.Fatalf("Resolutions = %v, want %v", caps.Resolutions, want)
	}
	if want := []string{"RGB24", "Grayscale8"}; !slices.Equal(caps.ColorModes, want) {
		t.Fatalf("ColorModes = %v, want %v", caps.ColorModes, want)
	}
	if want := []string{"Feeder"}; !slices.Equal(caps.InputSources, want) {
		t.Fatalf("InputSources = %v, want %v", caps.InputSources, want)
	}
	if want := []string{"Photo", "Document"}; !slices.Equal(caps.Intents, want) {
		t.Fatalf("Intents = %v, want %v", caps.Intents, want)
	}
	if want := []string{"Photo", "Text"}; !slices.Equal(caps.ContentTypes, want) {
		t.Fatalf("ContentTypes = %v, want %v", caps.ContentTypes, want)
	}
	if want := []string{"image/jpeg", "application/pdf"}; !slices.Equal(caps.DocumentFormats, want) {
		t.Fatalf("DocumentFormats = %v, want %v", caps.DocumentFormats, want)
	}
	if caps.MinWidth != 100 || caps.MaxWidth != 2000 || caps.MinHeight != 100 || caps.MaxHeight != 3000 {
		t.Fatalf("dimensions = [%d %d %d %d]", caps.MinWidth, caps.MaxWidth, caps.MinHeight, caps.MaxHeight)
	}
	if caps.SupportsDuplex {
		t.Fatal("SupportsDuplex = true, want false")
	}
}

func TestCapabilitiesDefaultsDimensionsWhenMissing(t *testing.T) {
	xmlBody := `<?xml version="1.0"?>
<ScannerCapabilities>
  <MakeAndModel>Minimal Scanner</MakeAndModel>
  <PlatenInputCaps>
    <ColorModes><ColorMode>RGB24</ColorMode></ColorModes>
    <SupportedResolutions>
      <DiscreteResolutions>
        <DiscreteResolution>
          <XResolution>300</XResolution>
          <YResolution>300</YResolution>
        </DiscreteResolution>
      </DiscreteResolutions>
    </SupportedResolutions>
  </PlatenInputCaps>
</ScannerCapabilities>`
	server := startFakeServer(t, func(state *fakeState) {
		state.capabilitiesBody = []byte(xmlBody)
	})
	client := scanner.NewEscLScanner(server.baseURL, scanner.Options{})

	caps, err := client.Capabilities()
	if err != nil {
		t.Fatalf("Capabilities returned error: %v", err)
	}
	if caps.MinWidth != 0 || caps.MaxWidth != 1 || caps.MinHeight != 0 || caps.MaxHeight != 1 {
		t.Fatalf("dimensions = [%d %d %d %d], want [0 1 0 1]", caps.MinWidth, caps.MaxWidth, caps.MinHeight, caps.MaxHeight)
	}
	if want := []string{"Platen"}; !slices.Equal(caps.InputSources, want) {
		t.Fatalf("InputSources = %v, want %v", caps.InputSources, want)
	}
}

func TestCapabilitiesHTTPError(t *testing.T) {
	server := startFakeServer(t, func(state *fakeState) {
		state.capabilitiesStatus = http.StatusInternalServerError
	})
	client := scanner.NewEscLScanner(server.baseURL, scanner.Options{})

	_, err := client.Capabilities()
	requireScanError(t, err, "500")
}

func TestCapabilitiesMalformedXML(t *testing.T) {
	server := startFakeServer(t, func(state *fakeState) {
		state.capabilitiesBody = []byte("<ScannerCapabilities><broken>")
	})
	client := scanner.NewEscLScanner(server.baseURL, scanner.Options{})

	_, err := client.Capabilities()
	requireScanError(t, err, "Capabilities parse failed")
}

func TestCapabilitiesEmptyBody(t *testing.T) {
	server := startFakeServer(t, func(state *fakeState) {
		state.capabilitiesBody = nil
	})
	client := scanner.NewEscLScanner(server.baseURL, scanner.Options{})

	_, err := client.Capabilities()
	requireScanError(t, err, "Capabilities parse failed")
}

func TestCapabilitiesIncompleteWithoutColorModes(t *testing.T) {
	xmlBody := `<?xml version="1.0"?>
<ScannerCapabilities>
  <MakeAndModel>Incomplete Scanner</MakeAndModel>
  <PlatenInputCaps>
    <SupportedResolutions>
      <DiscreteResolutions>
        <DiscreteResolution>
          <XResolution>300</XResolution>
          <YResolution>300</YResolution>
        </DiscreteResolution>
      </DiscreteResolutions>
    </SupportedResolutions>
  </PlatenInputCaps>
</ScannerCapabilities>
`
	server := startFakeServer(t, func(state *fakeState) {
		state.capabilitiesBody = []byte(xmlBody)
	})
	client := scanner.NewEscLScanner(server.baseURL, scanner.Options{})

	_, err := client.Capabilities()
	requireScanError(t, err, "incomplete")
}

func TestCapabilitiesMissingMakeAndModel(t *testing.T) {
	xmlBody := `<?xml version="1.0"?>
<ScannerCapabilities>
  <PlatenInputCaps>
    <SettingProfile>
      <ColorModes><ColorMode>RGB24</ColorMode></ColorModes>
      <SupportedResolutions>
        <DiscreteResolutions>
          <DiscreteResolution>
            <XResolution>300</XResolution>
            <YResolution>300</YResolution>
          </DiscreteResolution>
        </DiscreteResolutions>
      </SupportedResolutions>
    </SettingProfile>
  </PlatenInputCaps>
</ScannerCapabilities>
`
	server := startFakeServer(t, func(state *fakeState) {
		state.capabilitiesBody = []byte(xmlBody)
	})
	client := scanner.NewEscLScanner(server.baseURL, scanner.Options{})

	_, err := client.Capabilities()
	requireScanError(t, err, "incomplete")
}

func TestCapabilitiesConnectionRefused(t *testing.T) {
	port := unusedPort(t)
	client := scanner.NewEscLScanner(
		fmt.Sprintf("http://127.0.0.1:%d/eSCL", port),
		scanner.Options{Timeout: 5 * time.Second},
	)

	_, err := client.Capabilities()
	requireScanError(t, err, "Capabilities fetch failed")
}

func TestCapabilitiesUsesShorterCapabilitiesTimeout(t *testing.T) {
	server := startFakeServer(t, func(state *fakeState) {
		state.capabilitiesBody = []byte(syntheticCapsXML)
		state.delay = 200 * time.Millisecond
	})
	client := scanner.NewEscLScanner(server.baseURL, scanner.Options{
		Timeout:             5 * time.Second,
		CapabilitiesTimeout: 40 * time.Millisecond,
	})

	start := time.Now()
	_, err := client.Capabilities()
	elapsed := time.Since(start)
	requireScanError(t, err, "Capabilities fetch failed")
	if elapsed > time.Second {
		t.Fatalf("capabilities timeout took %v, expected shorter capabilities timeout", elapsed)
	}
}
