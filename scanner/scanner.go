// Package scanner implements a minimal eSCL (AirScan) client.
package scanner

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Scanner protocol constants.
const (
	A4Width          = 2480
	A4Height         = 3508
	BusyRetrySeconds = 15
	BusyRetryDelay   = 250 * time.Millisecond

	scanNamespace              = "http://schemas.hp.com/imaging/escl/2011/05/03"
	pwgNamespace               = "http://www.pwg.org/schemas/2010/12/sm"
	defaultTimeout             = 90 * time.Second
	defaultCapabilitiesTimeout = 4 * time.Second
	defaultBusyRetry           = BusyRetrySeconds * time.Second
	defaultMinDimension        = 0
	defaultMaxDimension        = 1
)

// ScanError reports a failure while talking to the scanner.
type ScanError struct {
	Message string
}

func (e *ScanError) Error() string {
	return e.Message
}

// Capabilities describes the scan options reported by a device.
type Capabilities struct {
	MakeAndModel    string
	Resolutions     []int
	ColorModes      []string
	InputSources    []string
	Intents         []string
	ContentTypes    []string
	DocumentFormats []string
	MinWidth        int
	MaxWidth        int
	MinHeight       int
	MaxHeight       int
	SupportsDuplex  bool
}

// ScanSettings are the settings for one scan job.
type ScanSettings struct {
	Resolution  int
	ColorMode   string
	PageWidth   int
	PageHeight  int
	Compression int
	Intent      string
	InputSource string
}

// DefaultScanSettings returns the default scan settings.
func DefaultScanSettings() ScanSettings {
	return ScanSettings{
		Resolution:  300,
		ColorMode:   "RGB24",
		PageWidth:   A4Width,
		PageHeight:  A4Height,
		Compression: 25,
		Intent:      "Document",
		InputSource: "Platen",
	}
}

// Options configures timeouts and busy retry behavior.
type Options struct {
	Timeout             time.Duration
	CapabilitiesTimeout time.Duration
	BusyRetry           time.Duration
	BusyRetryDelay      time.Duration
}

func (o Options) withDefaults() Options {
	if o.Timeout <= 0 {
		o.Timeout = defaultTimeout
	}
	if o.CapabilitiesTimeout <= 0 {
		o.CapabilitiesTimeout = defaultCapabilitiesTimeout
	}
	if o.BusyRetry <= 0 {
		o.BusyRetry = defaultBusyRetry
	}
	if o.BusyRetryDelay <= 0 {
		o.BusyRetryDelay = BusyRetryDelay
	}
	return o
}

// EscLScanner is a client for one eSCL scanner endpoint.
type EscLScanner struct {
	baseURL             string
	client              *http.Client
	timeout             time.Duration
	capabilitiesTimeout time.Duration
	busyRetry           time.Duration
	busyRetryDelay      time.Duration
}

// NewEscLScanner creates a scanner client for baseURL.
func NewEscLScanner(baseURL string, opts Options) *EscLScanner {
	opts = opts.withDefaults()
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	return &EscLScanner{
		baseURL:             strings.TrimRight(baseURL, "/"),
		client:              &http.Client{Transport: transport},
		timeout:             opts.Timeout,
		capabilitiesTimeout: opts.CapabilitiesTimeout,
		busyRetry:           opts.BusyRetry,
		busyRetryDelay:      opts.BusyRetryDelay,
	}
}

// Capabilities fetches and parses the scanner capabilities.
func (s *EscLScanner) Capabilities() (Capabilities, error) {
	endpoint := s.baseURL + "/ScannerCapabilities"
	timeout := min(s.timeout, s.capabilitiesTimeout)
	status, _, body, err := s.do(http.MethodGet, endpoint, "", nil, timeout)
	if err != nil {
		return Capabilities{}, &ScanError{
			Message: fmt.Sprintf("Capabilities fetch failed for %s: %v", endpoint, err),
		}
	}
	if status != http.StatusOK {
		return Capabilities{}, &ScanError{
			Message: fmt.Sprintf("Capabilities fetch failed: HTTP %d from %s", status, endpoint),
		}
	}
	return parseCapabilitiesXML(body, endpoint)
}

// Scan creates a scan job, fetches its first document, and deletes the job.
func (s *EscLScanner) Scan(settings ScanSettings) ([]byte, error) {
	if err := validateSettings(settings); err != nil {
		return nil, err
	}
	jobURL, err := s.createJob(settings)
	if err != nil {
		return nil, err
	}
	defer s.deleteJob(jobURL)
	return s.fetchDocument(jobURL)
}

func (s *EscLScanner) createJob(settings ScanSettings) (string, error) {
	endpoint := s.baseURL + "/ScanJobs"
	body := buildSettingsXML(settings)
	headers := map[string]string{"Content-Type": "text/xml", "Accept": "*/*"}
	deadline := time.Now().Add(s.busyRetry)
	for {
		status, header, _, err := s.do(http.MethodPost, endpoint, body, headers, s.timeout)
		if err != nil {
			return "", &ScanError{
				Message: fmt.Sprintf("Scan job creation failed for %s: %v", endpoint, err),
			}
		}
		if status == http.StatusServiceUnavailable && time.Now().Before(deadline) {
			time.Sleep(s.busyRetryDelay)
			continue
		}
		if status != http.StatusCreated {
			return "", &ScanError{
				Message: fmt.Sprintf(
					"Scan job creation failed: unexpected HTTP %d from %s, expected 201",
					status, endpoint,
				),
			}
		}
		location := header.Get("Location")
		if location == "" {
			return "", &ScanError{Message: "Scan job creation failed: missing Location header"}
		}
		return resolveJobURL(location, s.baseURL)
	}
}

func resolveJobURL(location, baseURL string) (string, error) {
	base, err := url.Parse(baseURL + "/")
	if err != nil {
		return "", &ScanError{
			Message: fmt.Sprintf("Scan job creation failed: invalid Location header: %v", err),
		}
	}
	ref, err := url.Parse(location)
	if err != nil {
		return "", &ScanError{
			Message: fmt.Sprintf("Scan job creation failed: invalid Location header: %v", err),
		}
	}
	return base.ResolveReference(ref).String(), nil
}

func (s *EscLScanner) fetchDocument(jobURL string) ([]byte, error) {
	endpoint := strings.TrimRight(jobURL, "/") + "/NextDocument"
	status, _, body, err := s.do(http.MethodGet, endpoint, "", nil, s.timeout)
	if err != nil {
		return nil, &ScanError{
			Message: fmt.Sprintf("Document fetch failed for %s: %v", endpoint, err),
		}
	}
	if status != http.StatusOK {
		return nil, &ScanError{
			Message: fmt.Sprintf("Document fetch failed: HTTP %d from %s", status, endpoint),
		}
	}
	return body, nil
}

func (s *EscLScanner) deleteJob(jobURL string) {
	_, _, _, _ = s.do(http.MethodDelete, jobURL, "", nil, s.timeout)
}

func (s *EscLScanner) do(
	method, rawURL, body string,
	headers map[string]string,
	timeout time.Duration,
) (int, http.Header, []byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, rawURL, reader)
	if err != nil {
		return 0, nil, nil, err
	}
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return 0, nil, nil, requestError(ctx, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, nil, nil, requestError(ctx, err)
	}
	return resp.StatusCode, resp.Header, data, nil
}

func requestError(ctx context.Context, err error) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
		return errors.New("request timed out")
	}
	return err
}

func validateSettings(settings ScanSettings) error {
	intFields := []struct {
		name  string
		value int
	}{
		{"resolution", settings.Resolution},
		{"pageWidth", settings.PageWidth},
		{"pageHeight", settings.PageHeight},
		{"compression", settings.Compression},
	}
	for _, field := range intFields {
		if field.value <= 0 {
			return fmt.Errorf("%s must be a positive integer, got %d", field.name, field.value)
		}
	}
	stringFields := []struct {
		name  string
		value string
	}{
		{"colorMode", settings.ColorMode},
		{"intent", settings.Intent},
		{"inputSource", settings.InputSource},
	}
	for _, field := range stringFields {
		if strings.TrimSpace(field.value) == "" {
			return fmt.Errorf(
				"%s must be a non-empty string, got %s",
				field.name, strconv.Quote(field.value),
			)
		}
	}
	return nil
}

var xmlEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")

func escapeXML(value string) string {
	return xmlEscaper.Replace(value)
}

func buildSettingsXML(settings ScanSettings) string {
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<scan:ScanSettings xmlns:scan="%s" xmlns:pwg="%s">
  <pwg:Version>2.6</pwg:Version>
  <scan:Intent>%s</scan:Intent>
  <pwg:ScanRegions>
    <pwg:ScanRegion>
      <pwg:Height>%s</pwg:Height>
      <pwg:Width>%s</pwg:Width>
      <pwg:XOffset>0</pwg:XOffset>
      <pwg:YOffset>0</pwg:YOffset>
    </pwg:ScanRegion>
  </pwg:ScanRegions>
  <pwg:InputSource>%s</pwg:InputSource>
  <scan:ColorMode>%s</scan:ColorMode>
  <scan:XResolution>%s</scan:XResolution>
  <scan:YResolution>%s</scan:YResolution>
  <pwg:DocumentFormat>image/jpeg</pwg:DocumentFormat>
  <scan:DocumentFormatExt>image/jpeg</scan:DocumentFormatExt>
  <scan:CompressionFactor>%s</scan:CompressionFactor>
</scan:ScanSettings>
`,
		scanNamespace,
		pwgNamespace,
		escapeXML(settings.Intent),
		strconv.Itoa(settings.PageHeight),
		strconv.Itoa(settings.PageWidth),
		escapeXML(settings.InputSource),
		escapeXML(settings.ColorMode),
		strconv.Itoa(settings.Resolution),
		strconv.Itoa(settings.Resolution),
		strconv.Itoa(settings.Compression),
	)
}

type xmlNode struct {
	name     string
	text     strings.Builder
	children []*xmlNode
}

func parseCapabilitiesXML(data []byte, endpoint string) (Capabilities, error) {
	root, err := parseXMLRoot(data)
	if err != nil {
		return Capabilities{}, &ScanError{
			Message: fmt.Sprintf("Capabilities parse failed for %s: %v", endpoint, err),
		}
	}
	return parseCapabilities(root)
}

func parseXMLRoot(data []byte) (*xmlNode, error) {
	decoder := xml.NewDecoder(bytes.NewReader(data))
	decoder.Strict = true
	var root *xmlNode
	var stack []*xmlNode
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		switch value := token.(type) {
		case xml.StartElement:
			node := &xmlNode{name: value.Name.Local}
			if len(stack) == 0 {
				if root != nil {
					return nil, errors.New("multiple root elements")
				}
				root = node
			} else {
				parent := stack[len(stack)-1]
				parent.children = append(parent.children, node)
			}
			stack = append(stack, node)
		case xml.EndElement:
			if len(stack) == 0 {
				return nil, errors.New("unexpected end element")
			}
			stack = stack[:len(stack)-1]
		case xml.CharData:
			if len(stack) > 0 {
				stack[len(stack)-1].text.Write(value)
			} else if strings.TrimSpace(string(value)) != "" {
				return nil, errors.New("unexpected text outside root element")
			}
		}
	}
	if root == nil {
		return nil, errors.New("missing root element")
	}
	if len(stack) != 0 {
		return nil, errors.New("unexpected end of input")
	}
	return root, nil
}

func parseCapabilities(root *xmlNode) (Capabilities, error) {
	elements := descendants(root)
	makeAndModel := findMakeAndModel(elements)
	if makeAndModel == "" {
		return Capabilities{}, &ScanError{
			Message: "Scanner capabilities are incomplete: missing MakeAndModel",
		}
	}
	capsElements := make([]*xmlNode, 0)
	for _, element := range elements {
		if strings.HasSuffix(element.name, "InputCaps") {
			capsElements = append(capsElements, element)
		}
	}
	resolutions := collectResolutions(capsElements)
	colorModes := collectValues(capsElements, map[string]bool{"ColorMode": true})
	if len(resolutions) == 0 || len(colorModes) == 0 {
		return Capabilities{}, &ScanError{
			Message: "Scanner capabilities are incomplete: missing resolutions or color modes",
		}
	}
	minWidth, maxWidth, minHeight, maxHeight := dimensions(capsElements)
	return Capabilities{
		MakeAndModel:    makeAndModel,
		Resolutions:     resolutions,
		ColorModes:      colorModes,
		InputSources:    collectInputSources(elements),
		Intents:         collectValues([]*xmlNode{root}, map[string]bool{"Intent": true}),
		ContentTypes:    collectValues(capsElements, map[string]bool{"ContentType": true}),
		DocumentFormats: collectValues(capsElements, map[string]bool{"DocumentFormat": true, "DocumentFormatExt": true}),
		MinWidth:        minWidth,
		MaxWidth:        maxWidth,
		MinHeight:       minHeight,
		MaxHeight:       maxHeight,
		SupportsDuplex:  hasDuplex(elements),
	}, nil
}

func descendants(node *xmlNode) []*xmlNode {
	out := []*xmlNode{node}
	for _, child := range node.children {
		out = append(out, descendants(child)...)
	}
	return out
}

func textOf(node *xmlNode) string {
	return strings.TrimSpace(node.text.String())
}

func childText(element *xmlNode, name string) (string, bool) {
	for _, child := range element.children {
		if child.name == name {
			return textOf(child), true
		}
	}
	return "", false
}

func childInteger(element *xmlNode, name string, fallback int) int {
	text, ok := childText(element, name)
	if !ok {
		return fallback
	}
	value, ok := parseStrictInteger(text)
	if !ok {
		return fallback
	}
	return value
}

func parseStrictInteger(text string) (int, bool) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return 0, false
	}
	value, err := strconv.Atoi(trimmed)
	if err != nil {
		return 0, false
	}
	return value, true
}

func resolutionValue(item *xmlNode) (int, bool) {
	xText, ok := childText(item, "XResolution")
	if !ok {
		return 0, false
	}
	x, ok := parseStrictInteger(xText)
	if !ok || x <= 0 {
		return 0, false
	}
	if yText, ok := childText(item, "YResolution"); ok {
		y, ok := parseStrictInteger(yText)
		if !ok || y != x {
			return 0, false
		}
	}
	return x, true
}

func collectResolutions(capsElements []*xmlNode) []int {
	seen := map[int]bool{}
	for _, caps := range capsElements {
		for _, item := range descendants(caps) {
			if item.name != "DiscreteResolution" {
				continue
			}
			if value, ok := resolutionValue(item); ok {
				seen[value] = true
			}
		}
	}
	resolutions := make([]int, 0, len(seen))
	for value := range seen {
		resolutions = append(resolutions, value)
	}
	sort.Ints(resolutions)
	return resolutions
}

func collectValues(containers []*xmlNode, names map[string]bool) []string {
	values := make([]string, 0)
	seen := map[string]bool{}
	for _, container := range containers {
		for _, item := range descendants(container) {
			if !names[item.name] {
				continue
			}
			text := textOf(item)
			if text != "" && !seen[text] {
				seen[text] = true
				values = append(values, text)
			}
		}
	}
	return values
}

func dimensions(capsElements []*xmlNode) (minWidth, maxWidth, minHeight, maxHeight int) {
	if len(capsElements) == 0 {
		return defaultMinDimension, defaultMaxDimension, defaultMinDimension, defaultMaxDimension
	}
	first := capsElements[0]
	minWidth = childInteger(first, "MinWidth", defaultMinDimension)
	maxWidth = childInteger(first, "MaxWidth", defaultMaxDimension)
	minHeight = childInteger(first, "MinHeight", defaultMinDimension)
	maxHeight = childInteger(first, "MaxHeight", defaultMaxDimension)
	for _, caps := range capsElements[1:] {
		minWidth = min(minWidth, childInteger(caps, "MinWidth", defaultMinDimension))
		maxWidth = max(maxWidth, childInteger(caps, "MaxWidth", defaultMaxDimension))
		minHeight = min(minHeight, childInteger(caps, "MinHeight", defaultMinDimension))
		maxHeight = max(maxHeight, childInteger(caps, "MaxHeight", defaultMaxDimension))
	}
	return minWidth, maxWidth, minHeight, maxHeight
}

func findMakeAndModel(elements []*xmlNode) string {
	for _, element := range elements {
		if element.name != "MakeAndModel" {
			continue
		}
		if text := textOf(element); text != "" {
			return text
		}
	}
	return ""
}

func collectInputSources(elements []*xmlNode) []string {
	hasPlaten, hasFeeder := false, false
	for _, element := range elements {
		if strings.Contains(element.name, "Platen") {
			hasPlaten = true
		}
		if strings.Contains(element.name, "Adf") || strings.Contains(element.name, "Feeder") {
			hasFeeder = true
		}
	}
	sources := make([]string, 0, 2)
	if hasPlaten {
		sources = append(sources, "Platen")
	}
	if hasFeeder {
		sources = append(sources, "Feeder")
	}
	return sources
}

func hasDuplex(elements []*xmlNode) bool {
	for _, element := range elements {
		if strings.Contains(element.name, "Duplex") {
			return true
		}
	}
	return false
}
