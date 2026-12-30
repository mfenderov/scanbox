package formmodel_test

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/mfenderov/scanbox/config"
	"github.com/mfenderov/scanbox/formmodel"
	"github.com/mfenderov/scanbox/scanner"
)

func testCaps(overrides ...func(*scanner.Capabilities)) scanner.Capabilities {
	caps := scanner.Capabilities{
		MakeAndModel:    "DeskJet 2700 All-in-One Printer series",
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
	for _, apply := range overrides {
		apply(&caps)
	}
	return caps
}

func optionValues(options []formmodel.FieldOption) []string {
	values := make([]string, 0, len(options))
	for _, option := range options {
		values = append(values, option.Value)
	}
	return values
}

func optionLabels(options []formmodel.FieldOption) []string {
	labels := make([]string, 0, len(options))
	for _, option := range options {
		labels = append(labels, option.Label)
	}
	return labels
}

func requireFormError(t *testing.T, err error, message string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected FormError containing %q, got nil", message)
	}
	var formErr *formmodel.FormError
	if !errors.As(err, &formErr) {
		t.Fatalf("expected FormError, got %T: %v", err, err)
	}
	if !strings.Contains(formErr.Message, message) {
		t.Fatalf("expected error containing %q, got %q", message, formErr.Message)
	}
}

func TestFallbackCapabilities(t *testing.T) {
	got := formmodel.FallbackCapabilities()
	want := scanner.Capabilities{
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
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("FallbackCapabilities() mismatch:\n got: %+v\nwant: %+v", got, want)
	}
}

func TestBuildFormOptionsUsesDeviceCapabilities(t *testing.T) {
	options := formmodel.BuildFormOptions(
		testCaps(),
		config.Config{DefaultDPI: 300, OCRLanguages: "deu+eng"},
		"",
	)

	if want := []string{"75", "100", "200", "300", "600", "1200"}; !slices.Equal(optionValues(options.Resolution), want) {
		t.Fatalf("Resolution values = %v, want %v", optionValues(options.Resolution), want)
	}
	if got := options.Resolution[len(options.Resolution)-1].Label; got != "1200 dpi" {
		t.Fatalf("last resolution label = %q, want 1200 dpi", got)
	}
	if options.DefaultResolution != "300" {
		t.Fatalf("DefaultResolution = %q, want 300", options.DefaultResolution)
	}

	if want := []string{"BlackAndWhite1", "Grayscale8", "RGB24"}; !slices.Equal(optionValues(options.ColorMode), want) {
		t.Fatalf("ColorMode values = %v, want %v", optionValues(options.ColorMode), want)
	}
	if want := []string{"Black & white", "Grayscale", "Colour"}; !slices.Equal(optionLabels(options.ColorMode), want) {
		t.Fatalf("ColorMode labels = %v, want %v", optionLabels(options.ColorMode), want)
	}
	if options.DefaultColorMode != "RGB24" {
		t.Fatalf("DefaultColorMode = %q, want RGB24", options.DefaultColorMode)
	}

	if want := []string{"Platen"}; !slices.Equal(optionValues(options.InputSource), want) {
		t.Fatalf("InputSource values = %v, want %v", optionValues(options.InputSource), want)
	}
	if options.InputSource[0].Label != "Flatbed" {
		t.Fatalf("input source label = %q, want Flatbed", options.InputSource[0].Label)
	}
	if options.DefaultInputSource != "Platen" {
		t.Fatalf("DefaultInputSource = %q, want Platen", options.DefaultInputSource)
	}

	if want := []string{"Document", "Photo", "TextAndGraphic", "Preview"}; !slices.Equal(optionValues(options.Intent), want) {
		t.Fatalf("Intent values = %v, want %v", optionValues(options.Intent), want)
	}
	if want := []string{"Document", "Photo", "Text & graphics", "Preview (fast)"}; !slices.Equal(optionLabels(options.Intent), want) {
		t.Fatalf("Intent labels = %v, want %v", optionLabels(options.Intent), want)
	}
	if options.DefaultIntent != "Document" {
		t.Fatalf("DefaultIntent = %q, want Document", options.DefaultIntent)
	}

	wantPageSizes := []string{"2480x3508", "2550x3300", "1748x2480", "2550x3508"}
	if !slices.Equal(optionValues(options.PageSize), wantPageSizes) {
		t.Fatalf("PageSize values = %v, want %v", optionValues(options.PageSize), wantPageSizes)
	}
	wantPageLabels := []string{
		"A4 (210 × 297 mm)",
		"Letter (216 × 279 mm)",
		"A5 (148 × 210 mm)",
		"Maximum (216 × 297 mm)",
	}
	if !slices.Equal(optionLabels(options.PageSize), wantPageLabels) {
		t.Fatalf("PageSize labels = %v, want %v", optionLabels(options.PageSize), wantPageLabels)
	}
	if options.DefaultPageSize != "2480x3508" {
		t.Fatalf("DefaultPageSize = %q, want 2480x3508", options.DefaultPageSize)
	}

	if want := []string{"pdf", "jpg"}; !slices.Equal(optionValues(options.Format), want) {
		t.Fatalf("Format values = %v, want %v", optionValues(options.Format), want)
	}
	if want := []string{"PDF", "JPG"}; !slices.Equal(optionLabels(options.Format), want) {
		t.Fatalf("Format labels = %v, want %v", optionLabels(options.Format), want)
	}
	if options.DefaultFormat != "pdf" {
		t.Fatalf("DefaultFormat = %q, want pdf", options.DefaultFormat)
	}

	if options.OCRLabel != "OCR (German + English)" {
		t.Fatalf("OCRLabel = %q, want OCR (German + English)", options.OCRLabel)
	}
	if options.CapabilitiesNotice != "" {
		t.Fatalf("CapabilitiesNotice = %q, want empty", options.CapabilitiesNotice)
	}
	if options.MakeAndModel != "DeskJet 2700 All-in-One Printer series" {
		t.Fatalf("MakeAndModel = %q", options.MakeAndModel)
	}
}

func TestBuildFormOptionsDefaultDPIFollowsConfigAndDeviceList(t *testing.T) {
	device := testCaps(func(c *scanner.Capabilities) {
		c.Resolutions = []int{100, 200, 600}
	})
	cases := []struct {
		name     string
		dpi      int
		expected string
	}{
		{"closest below", 300, "200"},
		{"exact match", 600, "600"},
		{"below minimum", 50, "100"},
		{"zero uses default 300", 0, "200"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			options := formmodel.BuildFormOptions(device, config.Config{DefaultDPI: tc.dpi}, "")
			if options.DefaultResolution != tc.expected {
				t.Fatalf("DefaultResolution = %q, want %q", options.DefaultResolution, tc.expected)
			}
		})
	}
}

func TestBuildFormOptionsColorDefaultFallsBackToFirstSupported(t *testing.T) {
	device := testCaps(func(c *scanner.Capabilities) {
		c.ColorModes = []string{"Grayscale8", "BlackAndWhite1"}
	})
	options := formmodel.BuildFormOptions(device, config.Config{DefaultDPI: 300}, "")
	if options.DefaultColorMode != "Grayscale8" {
		t.Fatalf("DefaultColorMode = %q, want Grayscale8", options.DefaultColorMode)
	}
}

func TestBuildFormOptionsSourcesAndIntentsWithoutPreferredDefaults(t *testing.T) {
	device := testCaps(func(c *scanner.Capabilities) {
		c.InputSources = []string{"Feeder"}
		c.Intents = []string{"Photo"}
	})
	options := formmodel.BuildFormOptions(device, config.Config{}, "")
	if len(options.InputSource) != 1 || options.InputSource[0].Label != "Document feeder" {
		t.Fatalf("InputSource = %+v", options.InputSource)
	}
	if options.DefaultInputSource != "Feeder" {
		t.Fatalf("DefaultInputSource = %q, want Feeder", options.DefaultInputSource)
	}
	if len(options.Intent) != 1 || options.Intent[0].Label != "Photo" {
		t.Fatalf("Intent = %+v", options.Intent)
	}
	if options.DefaultIntent != "Photo" {
		t.Fatalf("DefaultIntent = %q, want Photo", options.DefaultIntent)
	}
}

func TestBuildFormOptionsEmptyCapabilityListsUseBuiltInDefaults(t *testing.T) {
	device := scanner.Capabilities{
		Resolutions:  []int{0, -5},
		ColorModes:   []string{"", ""},
		InputSources: []string{""},
		Intents:      nil,
		MinWidth:     8,
		MaxWidth:     2480,
		MinHeight:    8,
		MaxHeight:    3508,
	}
	options := formmodel.BuildFormOptions(device, config.Config{}, "")
	if want := []string{"300"}; !slices.Equal(optionValues(options.Resolution), want) {
		t.Fatalf("Resolution values = %v, want %v", optionValues(options.Resolution), want)
	}
	if options.DefaultResolution != "300" {
		t.Fatalf("DefaultResolution = %q, want 300", options.DefaultResolution)
	}
	if options.DefaultColorMode != "RGB24" {
		t.Fatalf("DefaultColorMode = %q, want RGB24", options.DefaultColorMode)
	}
	if options.DefaultInputSource != "Platen" {
		t.Fatalf("DefaultInputSource = %q, want Platen", options.DefaultInputSource)
	}
	if options.DefaultIntent != "Document" {
		t.Fatalf("DefaultIntent = %q, want Document", options.DefaultIntent)
	}
}

func TestBuildFormOptionsNormalizesResolutions(t *testing.T) {
	device := testCaps(func(c *scanner.Capabilities) {
		c.Resolutions = []int{600, 200, 200, 0, -10, 300}
	})
	options := formmodel.BuildFormOptions(device, config.Config{DefaultDPI: 300}, "")
	if want := []string{"200", "300", "600"}; !slices.Equal(optionValues(options.Resolution), want) {
		t.Fatalf("Resolution values = %v, want %v", optionValues(options.Resolution), want)
	}
	if options.DefaultResolution != "300" {
		t.Fatalf("DefaultResolution = %q, want 300", options.DefaultResolution)
	}

	unsorted := testCaps(func(c *scanner.Capabilities) {
		c.Resolutions = []int{600, 100}
	})
	options = formmodel.BuildFormOptions(unsorted, config.Config{DefaultDPI: 300}, "")
	if want := []string{"100", "600"}; !slices.Equal(optionValues(options.Resolution), want) {
		t.Fatalf("Resolution values = %v, want %v", optionValues(options.Resolution), want)
	}
	if options.DefaultResolution != "100" {
		t.Fatalf("DefaultResolution = %q, want 100", options.DefaultResolution)
	}
}

func TestBuildFormOptionsPageSizesFilteredByCapabilities(t *testing.T) {
	narrow := testCaps(func(c *scanner.Capabilities) {
		c.MaxWidth = 2480
		c.MaxHeight = 3508
		c.MinWidth = 8
		c.MinHeight = 8
	})
	options := formmodel.BuildFormOptions(narrow, config.Config{}, "")
	if want := []string{"2480x3508", "1748x2480"}; !slices.Equal(optionValues(options.PageSize), want) {
		t.Fatalf("narrow PageSize values = %v, want %v", optionValues(options.PageSize), want)
	}

	tiny := testCaps(func(c *scanner.Capabilities) {
		c.MaxWidth = 1000
		c.MaxHeight = 1000
	})
	options = formmodel.BuildFormOptions(tiny, config.Config{}, "")
	if want := []string{"1000x1000"}; !slices.Equal(optionValues(options.PageSize), want) {
		t.Fatalf("tiny PageSize values = %v, want %v", optionValues(options.PageSize), want)
	}
	if got := options.PageSize[0].Label; got != "Maximum (85 × 85 mm)" {
		t.Fatalf("tiny PageSize label = %q, want Maximum (85 × 85 mm)", got)
	}

	none := testCaps(func(c *scanner.Capabilities) {
		c.MaxWidth = 0
		c.MaxHeight = 0
	})
	options = formmodel.BuildFormOptions(none, config.Config{}, "")
	if len(options.PageSize) != 1 || options.PageSize[0].Value != "2480x3508" ||
		options.PageSize[0].Label != "A4 (210 × 297 mm)" {
		t.Fatalf("fallback PageSize = %+v, want A4 fallback", options.PageSize)
	}
	if options.DefaultPageSize != "2480x3508" {
		t.Fatalf("DefaultPageSize = %q, want 2480x3508", options.DefaultPageSize)
	}
}

func TestBuildFormOptionsUnknownModesKeepRawLabels(t *testing.T) {
	device := testCaps(func(c *scanner.Capabilities) {
		c.ColorModes = []string{"CMYK"}
		c.InputSources = []string{"Camera"}
		c.Intents = []string{"Custom"}
	})
	options := formmodel.BuildFormOptions(device, config.Config{}, "")
	if options.ColorMode[0].Label != "CMYK" || options.DefaultColorMode != "CMYK" {
		t.Fatalf("ColorMode = %+v, default = %q", options.ColorMode, options.DefaultColorMode)
	}
	if options.InputSource[0].Label != "Camera" || options.DefaultInputSource != "Camera" {
		t.Fatalf("InputSource = %+v, default = %q", options.InputSource, options.DefaultInputSource)
	}
	if options.Intent[0].Label != "Custom" || options.DefaultIntent != "Custom" {
		t.Fatalf("Intent = %+v, default = %q", options.Intent, options.DefaultIntent)
	}
}

func TestBuildFormOptionsFallbackCapabilities(t *testing.T) {
	options := formmodel.BuildFormOptions(formmodel.FallbackCapabilities(), config.Config{}, "")
	if options.DefaultResolution != "300" {
		t.Fatalf("DefaultResolution = %q, want 300", options.DefaultResolution)
	}
	if options.DefaultPageSize != "2480x3508" {
		t.Fatalf("DefaultPageSize = %q, want 2480x3508", options.DefaultPageSize)
	}
	if options.DefaultColorMode != "RGB24" {
		t.Fatalf("DefaultColorMode = %q, want RGB24", options.DefaultColorMode)
	}
	if want := []string{"pdf", "jpg"}; !slices.Equal(optionValues(options.Format), want) {
		t.Fatalf("Format values = %v, want %v", optionValues(options.Format), want)
	}
	if want := []string{"100", "200", "300", "600"}; !slices.Equal(optionValues(options.Resolution), want) {
		t.Fatalf("Resolution values = %v, want %v", optionValues(options.Resolution), want)
	}
	if want := []string{"2480x3508", "1748x2480"}; !slices.Equal(optionValues(options.PageSize), want) {
		t.Fatalf("PageSize values = %v, want %v", optionValues(options.PageSize), want)
	}
}

func TestBuildFormOptionsNoticeAndOCRLabel(t *testing.T) {
	withNotice := formmodel.BuildFormOptions(testCaps(), config.Config{}, "Using fallback capabilities.")
	if withNotice.CapabilitiesNotice != "Using fallback capabilities." {
		t.Fatalf("CapabilitiesNotice = %q", withNotice.CapabilitiesNotice)
	}

	custom := formmodel.BuildFormOptions(testCaps(), config.Config{OCRLanguages: "deu+xya"}, "")
	if custom.OCRLabel != "OCR (German + xya)" {
		t.Fatalf("OCRLabel = %q, want OCR (German + xya)", custom.OCRLabel)
	}

	empty := formmodel.BuildFormOptions(testCaps(), config.Config{OCRLanguages: " + "}, "")
	if empty.OCRLabel != "OCR" {
		t.Fatalf("OCRLabel = %q, want OCR", empty.OCRLabel)
	}

	multi := formmodel.BuildFormOptions(testCaps(), config.Config{OCRLanguages: "eng+fra+ukr"}, "")
	if multi.OCRLabel != "OCR (English + French + Ukrainian)" {
		t.Fatalf("OCRLabel = %q", multi.OCRLabel)
	}

	defaulted := formmodel.BuildFormOptions(testCaps(), config.Config{}, "")
	if defaulted.OCRLabel != "OCR (German + English)" {
		t.Fatalf("default OCRLabel = %q, want OCR (German + English)", defaulted.OCRLabel)
	}
}

func TestParseScanFormFull(t *testing.T) {
	form := map[string]string{
		"name":         "My Scan",
		"folder":       "/tmp/target",
		"fmt":          "jpg",
		"dpi":          "600",
		"color":        "Grayscale8",
		"input_source": "Platen",
		"intent":       "TextAndGraphic",
		"page_size":    "2550x3300",
		"ocr":          "on",
		"combine":      "on",
	}
	var seen []string
	resolver := func(value string) (string, error) {
		seen = append(seen, value)
		return value + "/resolved", nil
	}

	request, err := formmodel.ParseScanForm(form, testCaps(), config.Config{}, resolver)
	if err != nil {
		t.Fatalf("ParseScanForm returned error: %v", err)
	}
	if want := []string{"/tmp/target"}; !slices.Equal(seen, want) {
		t.Fatalf("resolver calls = %v, want %v", seen, want)
	}
	if request.Name != "My Scan" || request.Folder != "/tmp/target/resolved" {
		t.Fatalf("name/folder = %q/%q", request.Name, request.Folder)
	}
	if request.Fmt != "jpg" || !request.OCR || !request.Combine || request.Resolution != 600 {
		t.Fatalf("request flags/resolution = %+v", request)
	}
	wantSettings := scanner.ScanSettings{
		Resolution:  600,
		ColorMode:   "Grayscale8",
		PageWidth:   2550,
		PageHeight:  3300,
		Compression: 25,
		Intent:      "TextAndGraphic",
		InputSource: "Platen",
	}
	if request.Settings != wantSettings {
		t.Fatalf("Settings = %+v, want %+v", request.Settings, wantSettings)
	}
}

func TestParseScanFormDefaultsOptionalFields(t *testing.T) {
	form := map[string]string{
		"name":   "Minimal",
		"folder": "/tmp/target",
		"fmt":    "pdf",
		"dpi":    "300",
		"color":  "RGB24",
	}
	request, err := formmodel.ParseScanForm(form, testCaps(), config.Config{}, func(value string) (string, error) {
		return value, nil
	})
	if err != nil {
		t.Fatalf("ParseScanForm returned error: %v", err)
	}
	if request.Fmt != "pdf" || request.OCR || request.Combine {
		t.Fatalf("request flags = %+v", request)
	}
	if request.Settings.InputSource != "Platen" || request.Settings.Intent != "Document" {
		t.Fatalf("settings defaults = %+v", request.Settings)
	}
	if request.Settings.PageWidth != 2480 || request.Settings.PageHeight != 3508 || request.Settings.Compression != 25 {
		t.Fatalf("page/compression = %+v", request.Settings)
	}
}

func TestParseScanFormMissingFieldDefaults(t *testing.T) {
	var seenFolders []string
	form := map[string]string{"name": "Defaults", "dpi": "300"}
	request, err := formmodel.ParseScanForm(form, testCaps(), config.Config{}, func(value string) (string, error) {
		seenFolders = append(seenFolders, value)
		return "/tmp/default", nil
	})
	if err != nil {
		t.Fatalf("ParseScanForm returned error: %v", err)
	}
	if want := []string{""}; !slices.Equal(seenFolders, want) {
		t.Fatalf("folder resolver calls = %v, want %v", seenFolders, want)
	}
	if request.Fmt != "pdf" || request.Folder != "/tmp/default" {
		t.Fatalf("fmt/folder = %q/%q", request.Fmt, request.Folder)
	}
	if request.Settings.ColorMode != "RGB24" || request.Settings.InputSource != "Platen" {
		t.Fatalf("defaults = %+v", request.Settings)
	}
	if request.Settings.Intent != "Document" || request.Settings.PageWidth != 2480 || request.Settings.PageHeight != 3508 {
		t.Fatalf("defaults = %+v", request.Settings)
	}
}

func TestParseScanFormPresenceFlags(t *testing.T) {
	form := map[string]string{
		"name":    "Flags",
		"dpi":     "300",
		"ocr":     "",
		"combine": "off",
	}
	request, err := formmodel.ParseScanForm(form, testCaps(), config.Config{}, func(value string) (string, error) {
		return value, nil
	})
	if err != nil {
		t.Fatalf("ParseScanForm returned error: %v", err)
	}
	if !request.OCR || !request.Combine {
		t.Fatalf("OCR/Combine = %v/%v, want true/true when keys exist", request.OCR, request.Combine)
	}
}

func TestParseScanFormAcceptsMaximumPageSize(t *testing.T) {
	device := testCaps(func(c *scanner.Capabilities) {
		c.MaxWidth = 1000
		c.MaxHeight = 1000
	})
	form := map[string]string{
		"name":      "Tiny",
		"folder":    "/tmp",
		"fmt":       "pdf",
		"dpi":       "300",
		"page_size": "1000x1000",
	}
	request, err := formmodel.ParseScanForm(form, device, config.Config{}, func(value string) (string, error) {
		return value, nil
	})
	if err != nil {
		t.Fatalf("ParseScanForm returned error: %v", err)
	}
	if request.Settings.PageWidth != 1000 || request.Settings.PageHeight != 1000 {
		t.Fatalf("page size = %dx%d, want 1000x1000", request.Settings.PageWidth, request.Settings.PageHeight)
	}

	form["page_size"] = "2480x3508"
	_, err = formmodel.ParseScanForm(form, device, config.Config{}, func(value string) (string, error) {
		return value, nil
	})
	requireFormError(t, err, "Unsupported page size")
}

func TestParseScanFormUsesDeviceCapabilitiesForChoices(t *testing.T) {
	device := testCaps(func(c *scanner.Capabilities) {
		c.Resolutions = []int{150, 425}
		c.ColorModes = []string{"CMYK"}
		c.InputSources = []string{"Feeder"}
		c.Intents = []string{"Photo"}
	})
	resolver := func(value string) (string, error) { return value, nil }

	explicit := map[string]string{
		"name":         "Custom",
		"folder":       "/tmp",
		"fmt":          "jpg",
		"dpi":          "425",
		"color":        "CMYK",
		"input_source": "Feeder",
		"intent":       "Photo",
		"page_size":    "2480x3508",
	}
	request, err := formmodel.ParseScanForm(explicit, device, config.Config{}, resolver)
	if err != nil {
		t.Fatalf("ParseScanForm returned error: %v", err)
	}
	if request.Resolution != 425 || request.Settings.ColorMode != "CMYK" ||
		request.Settings.InputSource != "Feeder" || request.Settings.Intent != "Photo" {
		t.Fatalf("request = %+v", request)
	}

	minimal := map[string]string{"name": "Minimal", "dpi": "150"}
	request, err = formmodel.ParseScanForm(minimal, device, config.Config{}, resolver)
	if err != nil {
		t.Fatalf("ParseScanForm returned error: %v", err)
	}
	if request.Settings.ColorMode != "CMYK" || request.Settings.InputSource != "Feeder" ||
		request.Settings.Intent != "Photo" {
		t.Fatalf("default choices = %+v", request.Settings)
	}
}

func TestParseScanFormResolutionFallbackWhenDeviceHasNoValidResolutions(t *testing.T) {
	resolver := func(value string) (string, error) { return value, nil }
	for _, resolutions := range [][]int{nil, {}, {0, -1}} {
		device := testCaps(func(c *scanner.Capabilities) {
			c.Resolutions = resolutions
		})
		form := map[string]string{"name": "Fallback", "dpi": "300"}
		if _, err := formmodel.ParseScanForm(form, device, config.Config{}, resolver); err != nil {
			t.Fatalf("resolutions %v: expected 300 to be accepted, got %v", resolutions, err)
		}
		form["dpi"] = "200"
		_, err := formmodel.ParseScanForm(form, device, config.Config{}, resolver)
		requireFormError(t, err, "Unsupported quality")
	}
}

func TestParseScanFormRejectsInvalidValues(t *testing.T) {
	baseForm := map[string]string{
		"name":         "My Scan",
		"folder":       "/tmp/target",
		"fmt":          "pdf",
		"dpi":          "300",
		"color":        "RGB24",
		"input_source": "Platen",
		"intent":       "Document",
		"page_size":    "2480x3508",
		"ocr":          "on",
		"combine":      "on",
	}
	cases := []struct {
		name          string
		overrides     map[string]string
		resolverError string
		message       string
	}{
		{"path traversal name", map[string]string{"name": "../evil"}, "", "Name may only contain"},
		{"empty name", map[string]string{"name": ""}, "", "Name may only contain"},
		{"blank name", map[string]string{"name": "   "}, "", "Name may only contain"},
		{"hidden name", map[string]string{"name": ".hidden"}, "", "Name may only contain"},
		{"too long name", map[string]string{"name": strings.Repeat("a", 121)}, "", "Name may only contain"},
		{"resolver error", map[string]string{"folder": "bad"}, "Pick a valid target folder.", "valid target folder"},
		{"docx format", map[string]string{"fmt": "docx"}, "", "Unsupported format"},
		{"pdfa format", map[string]string{"fmt": "pdfa"}, "", "Unsupported format"},
		{"png format", map[string]string{"fmt": "png"}, "", "Unsupported format"},
		{"empty format", map[string]string{"fmt": ""}, "", "Unsupported format"},
		{"unsupported dpi", map[string]string{"dpi": "150"}, "", "Unsupported quality"},
		{"non numeric dpi", map[string]string{"dpi": "abc"}, "", "Unsupported quality"},
		{"empty dpi", map[string]string{"dpi": ""}, "", "Unsupported quality"},
		{"unsupported color", map[string]string{"color": "CMYK"}, "", "Unsupported colour"},
		{"unsupported source", map[string]string{"input_source": "Feeder"}, "", "Unsupported input source"},
		{"unsupported intent", map[string]string{"intent": "Custom"}, "", "Unsupported scan mode"},
		{"unlisted page size", map[string]string{"page_size": "100x100"}, "", "Unsupported page size"},
		{"junk page size", map[string]string{"page_size": "junk"}, "", "Unsupported page size"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			form := make(map[string]string, len(baseForm)+len(tc.overrides))
			for key, value := range baseForm {
				form[key] = value
			}
			for key, value := range tc.overrides {
				form[key] = value
			}
			resolverErr := errors.New(tc.resolverError)
			resolver := func(value string) (string, error) {
				if tc.resolverError != "" && value == "bad" {
					return "", resolverErr
				}
				return value, nil
			}

			_, err := formmodel.ParseScanForm(form, testCaps(), config.Config{}, resolver)
			if tc.resolverError != "" {
				if err == nil {
					t.Fatalf("expected resolver error %q, got nil", tc.resolverError)
				}
				var formErr *formmodel.FormError
				if errors.As(err, &formErr) {
					t.Fatalf("expected resolver error, got FormError: %v", err)
				}
				if err.Error() != tc.resolverError {
					t.Fatalf("resolver error = %q, want %q", err.Error(), tc.resolverError)
				}
				if !strings.Contains(err.Error(), tc.message) {
					t.Fatalf("resolver error %q does not contain %q", err.Error(), tc.message)
				}
				return
			}
			requireFormError(t, err, tc.message)
		})
	}
}

func TestParseScanFormAccepts120CharacterName(t *testing.T) {
	name := strings.Repeat("a", 120)
	form := map[string]string{
		"name":   name,
		"folder": "/tmp",
		"fmt":    "pdf",
		"dpi":    "300",
	}
	request, err := formmodel.ParseScanForm(form, testCaps(), config.Config{}, func(value string) (string, error) {
		return value, nil
	})
	if err != nil {
		t.Fatalf("ParseScanForm returned error: %v", err)
	}
	if request.Name != name {
		t.Fatalf("Name = %q, want %q", request.Name, name)
	}
}
