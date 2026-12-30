// Package formmodel builds scanner form options and parses scan form submissions.
package formmodel

import (
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/mfenderov/scanbox/config"
	"github.com/mfenderov/scanbox/scanner"
)

// FieldOption is one choice in a form select.
type FieldOption struct {
	Value string
	Label string
}

// FormOptions is the view model for the scan form.
type FormOptions struct {
	Resolution         []FieldOption
	ColorMode          []FieldOption
	InputSource        []FieldOption
	Intent             []FieldOption
	PageSize           []FieldOption
	Format             []FieldOption
	DefaultResolution  string
	DefaultColorMode   string
	DefaultInputSource string
	DefaultIntent      string
	DefaultPageSize    string
	DefaultFormat      string
	OCRLabel           string
	CapabilitiesNotice string
	MakeAndModel       string
}

// FormError reports invalid scan form input.
type FormError struct {
	Message string
}

func (e *FormError) Error() string {
	return e.Message
}

func formError(message string) error {
	return &FormError{Message: message}
}

// ScanRequest is a validated scan form submission.
type ScanRequest struct {
	Name       string
	Folder     string
	Fmt        string
	OCR        bool
	Combine    bool
	Resolution int
	Settings   scanner.ScanSettings
}

var colorLabels = map[string]string{
	"RGB24":          "Colour",
	"Grayscale8":     "Grayscale",
	"BlackAndWhite1": "Black & white",
}

var sourceLabels = map[string]string{
	"Platen": "Flatbed",
	"Feeder": "Document feeder",
}

var intentLabels = map[string]string{
	"Document":       "Document",
	"Photo":          "Photo",
	"TextAndGraphic": "Text & graphics",
	"Preview":        "Preview (fast)",
}

var languageLabels = map[string]string{
	"deu": "German",
	"eng": "English",
	"fra": "French",
	"spa": "Spanish",
	"ita": "Italian",
	"nld": "Dutch",
	"pol": "Polish",
	"por": "Portuguese",
	"rus": "Russian",
	"tur": "Turkish",
	"ukr": "Ukrainian",
}

type paperSize struct {
	name   string
	width  int
	height int
}

var paperSizes = []paperSize{
	{name: "A4", width: 2480, height: 3508},
	{name: "Letter", width: 2550, height: 3300},
	{name: "A5", width: 1748, height: 2480},
}

var namePattern = regexp.MustCompile(`^[A-Za-z0-9 _.-]+$`)

const nameErrorMessage = "Name may only contain letters, digits, spaces, '.', '_' and '-'."

// FallbackCapabilities returns generic capabilities used when a scanner is unreachable.
func FallbackCapabilities() scanner.Capabilities {
	return scanner.Capabilities{
		MakeAndModel:    "",
		Resolutions:     []int{100, 200, 300, 600},
		ColorModes:      []string{"RGB24", "Grayscale8", "BlackAndWhite1"},
		InputSources:    []string{"Platen"},
		Intents:         []string{"Document", "Photo", "TextAndGraphic"},
		ContentTypes:    []string{},
		DocumentFormats: []string{"image/jpeg"},
		MinWidth:        8,
		MaxWidth:        2480,
		MinHeight:       8,
		MaxHeight:       3508,
		SupportsDuplex:  false,
	}
}

// BuildFormOptions turns scanner capabilities and config into form options.
func BuildFormOptions(capabilities scanner.Capabilities, cfg config.Config, notice string) FormOptions {
	resolutions := normalizeResolutions(capabilities.Resolutions)
	colors := nonEmptyOr(capabilities.ColorModes, []string{"RGB24"})
	sources := nonEmptyOr(capabilities.InputSources, []string{"Platen"})
	intents := nonEmptyOr(capabilities.Intents, []string{"Document"})
	sizes := pageSizeOptions(capabilities)
	preferredDPI := cfg.DPI()
	return FormOptions{
		Resolution:         resolutionOptions(resolutions),
		ColorMode:          labelOptions(colors, colorLabels),
		InputSource:        labelOptions(sources, sourceLabels),
		Intent:             labelOptions(intents, intentLabels),
		PageSize:           sizes,
		Format:             []FieldOption{{Value: "pdf", Label: "PDF"}, {Value: "jpg", Label: "JPG"}},
		DefaultResolution:  strconv.Itoa(closestResolution(resolutions, preferredDPI)),
		DefaultColorMode:   chooseDefault(colors, "RGB24"),
		DefaultInputSource: chooseDefault(sources, "Platen"),
		DefaultIntent:      chooseDefault(intents, "Document"),
		DefaultPageSize:    sizes[0].Value,
		DefaultFormat:      "pdf",
		OCRLabel:           ocrLabel(cfg.OCRLanguage()),
		CapabilitiesNotice: notice,
		MakeAndModel:       capabilities.MakeAndModel,
	}
}

// ParseScanForm validates a submitted form and resolves its scan request.
func ParseScanForm(
	form map[string]string,
	capabilities scanner.Capabilities,
	cfg config.Config,
	folderResolver func(string) (string, error),
) (ScanRequest, error) {
	name := strings.TrimSpace(form["name"])
	if !isValidName(name) {
		return ScanRequest{}, formError(nameErrorMessage)
	}
	folder, err := folderResolver(form["folder"])
	if err != nil {
		return ScanRequest{}, err
	}
	formatValue, hasFormat := form["fmt"]
	if !hasFormat {
		formatValue = "pdf"
	}
	if formatValue != "pdf" && formatValue != "jpg" {
		return ScanRequest{}, formError("Unsupported format.")
	}
	resolution, err := parseResolution(form["dpi"], capabilities)
	if err != nil {
		return ScanRequest{}, err
	}
	colorMode, err := parseChoice(
		form["color"], capabilities.ColorModes, []string{"RGB24"}, "Unsupported colour.",
	)
	if err != nil {
		return ScanRequest{}, err
	}
	inputSource, err := parseChoice(
		form["input_source"], capabilities.InputSources, []string{"Platen"},
		"Unsupported input source.",
	)
	if err != nil {
		return ScanRequest{}, err
	}
	intent, err := parseChoice(
		form["intent"], capabilities.Intents, []string{"Document"}, "Unsupported scan mode.",
	)
	if err != nil {
		return ScanRequest{}, err
	}
	sizes := pageSizeOptions(capabilities)
	pageSize := form["page_size"]
	if pageSize == "" {
		pageSize = sizes[0].Value
	}
	pageWidth, pageHeight, err := parsePageSize(pageSize, sizes)
	if err != nil {
		return ScanRequest{}, err
	}
	_, ocr := form["ocr"]
	_, combine := form["combine"]
	return ScanRequest{
		Name:       name,
		Folder:     folder,
		Fmt:        formatValue,
		OCR:        ocr,
		Combine:    combine,
		Resolution: resolution,
		Settings: scanner.ScanSettings{
			Resolution:  resolution,
			ColorMode:   colorMode,
			PageWidth:   pageWidth,
			PageHeight:  pageHeight,
			Compression: 25,
			Intent:      intent,
			InputSource: inputSource,
		},
	}, nil
}

func resolutionOptions(resolutions []int) []FieldOption {
	options := make([]FieldOption, 0, len(resolutions))
	for _, resolution := range resolutions {
		options = append(options, FieldOption{
			Value: strconv.Itoa(resolution),
			Label: fmt.Sprintf("%d dpi", resolution),
		})
	}
	return options
}

func labelOptions(values []string, labels map[string]string) []FieldOption {
	options := make([]FieldOption, 0, len(values))
	for _, value := range values {
		label, ok := labels[value]
		if !ok {
			label = value
		}
		options = append(options, FieldOption{Value: value, Label: label})
	}
	return options
}

func normalizeResolutions(resolutions []int) []int {
	seen := make(map[int]bool, len(resolutions))
	unique := make([]int, 0, len(resolutions))
	for _, resolution := range resolutions {
		if resolution <= 0 || seen[resolution] {
			continue
		}
		seen[resolution] = true
		unique = append(unique, resolution)
	}
	sort.Ints(unique)
	if len(unique) == 0 {
		return []int{300}
	}
	return unique
}

func closestResolution(resolutions []int, preferred int) int {
	chosen := resolutions[0]
	for _, resolution := range resolutions {
		if resolution == preferred {
			return preferred
		}
		if resolution <= preferred {
			chosen = resolution
		}
	}
	return chosen
}

func nonEmptyOr(values, fallback []string) []string {
	filtered := make([]string, 0, len(values))
	for _, value := range values {
		if value != "" {
			filtered = append(filtered, value)
		}
	}
	if len(filtered) == 0 {
		return append([]string(nil), fallback...)
	}
	return filtered
}

func chooseDefault(values []string, preferred string) string {
	for _, value := range values {
		if value == preferred {
			return preferred
		}
	}
	return values[0]
}

func fits(capabilities scanner.Capabilities, width, height int) bool {
	return capabilities.MinWidth <= width && width <= capabilities.MaxWidth &&
		capabilities.MinHeight <= height && height <= capabilities.MaxHeight
}

func roundHalfEven(value float64) int {
	lower := math.Floor(value)
	fraction := value - lower
	if fraction > 0.5 {
		return int(lower) + 1
	}
	if fraction < 0.5 {
		return int(lower)
	}
	if int64(lower)%2 == 0 {
		return int(lower)
	}
	return int(lower) + 1
}

func millimetres(units int) int {
	return roundHalfEven((float64(units) / 300) * 25.4)
}

func pageSizeOptions(capabilities scanner.Capabilities) []FieldOption {
	options := make([]FieldOption, 0, len(paperSizes)+1)
	for _, size := range paperSizes {
		if fits(capabilities, size.width, size.height) {
			options = append(options, FieldOption{
				Value: fmt.Sprintf("%dx%d", size.width, size.height),
				Label: fmt.Sprintf(
					"%s (%d × %d mm)",
					size.name, millimetres(size.width), millimetres(size.height),
				),
			})
		}
	}
	maxValue := fmt.Sprintf("%dx%d", capabilities.MaxWidth, capabilities.MaxHeight)
	if capabilities.MaxWidth > 0 && capabilities.MaxHeight > 0 &&
		!hasOptionValue(options, maxValue) {
		options = append(options, FieldOption{
			Value: maxValue,
			Label: fmt.Sprintf(
				"Maximum (%d × %d mm)",
				millimetres(capabilities.MaxWidth), millimetres(capabilities.MaxHeight),
			),
		})
	}
	if len(options) == 0 {
		return []FieldOption{{Value: "2480x3508", Label: "A4 (210 × 297 mm)"}}
	}
	return options
}

func hasOptionValue(options []FieldOption, value string) bool {
	for _, option := range options {
		if option.Value == value {
			return true
		}
	}
	return false
}

func ocrLabel(languages string) string {
	parts := make([]string, 0)
	for _, raw := range strings.Split(languages, "+") {
		part := strings.TrimSpace(raw)
		if part == "" {
			continue
		}
		if label, ok := languageLabels[part]; ok {
			parts = append(parts, label)
		} else {
			parts = append(parts, part)
		}
	}
	if len(parts) == 0 {
		return "OCR"
	}
	return "OCR (" + strings.Join(parts, " + ") + ")"
}

func isValidName(name string) bool {
	return len(name) > 0 && len(name) <= 120 &&
		!strings.HasPrefix(name, ".") && namePattern.MatchString(name)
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

func parseResolution(raw string, capabilities scanner.Capabilities) (int, error) {
	allowed := make([]int, 0, len(capabilities.Resolutions))
	for _, resolution := range capabilities.Resolutions {
		if resolution > 0 {
			allowed = append(allowed, resolution)
		}
	}
	if len(allowed) == 0 {
		allowed = []int{300}
	}
	parsed, ok := parseStrictInteger(raw)
	if !ok || !containsInt(allowed, parsed) {
		return 0, formError("Unsupported quality.")
	}
	return parsed, nil
}

func containsInt(values []int, target int) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func parseChoice(raw string, values, preferred []string, message string) (string, error) {
	allowed := nonEmptyOr(values, preferred)
	fallback := allowed[0]
	for _, candidate := range preferred {
		if containsString(allowed, candidate) {
			fallback = candidate
			break
		}
	}
	choice := raw
	if choice == "" {
		choice = fallback
	}
	if !containsString(allowed, choice) {
		return "", formError(message)
	}
	return choice, nil
}

func parsePageSize(pageSize string, sizes []FieldOption) (int, int, error) {
	if !hasOptionValue(sizes, pageSize) {
		return 0, 0, formError("Unsupported page size.")
	}
	separator := strings.Index(pageSize, "x")
	if separator < 0 {
		return 0, 0, formError("Unsupported page size.")
	}
	width, okWidth := parseStrictInteger(pageSize[:separator])
	height, okHeight := parseStrictInteger(pageSize[separator+1:])
	if !okWidth || !okHeight {
		return 0, 0, formError("Unsupported page size.")
	}
	return width, height, nil
}
