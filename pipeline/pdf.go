package pipeline

import (
	"bytes"
	"context"
	"fmt"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
)

type pdfPageImage struct {
	data       []byte
	width      int
	height     int
	colorSpace string
	invert     bool
}

func assembleImagePDF(pageImages []string, dpi int, title string) ([]byte, error) {
	pages := make([]pdfPageImage, 0, len(pageImages))
	for _, pageImage := range pageImages {
		page, err := loadPDFPageImage(pageImage)
		if err != nil {
			return nil, pipelineErrorf("Could not assemble PDF from pages: %v", err)
		}
		pages = append(pages, page)
	}
	return buildImagePDF(pages, dpi, title), nil
}

func loadPDFPageImage(path string) (pdfPageImage, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return pdfPageImage{}, err
	}
	config, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return pdfPageImage{}, err
	}
	colorSpace, invert, err := jpegPDFColorSpace(config.ColorModel)
	if err != nil {
		return pdfPageImage{}, err
	}
	return pdfPageImage{
		data:       data,
		width:      config.Width,
		height:     config.Height,
		colorSpace: colorSpace,
		invert:     invert,
	}, nil
}

func jpegPDFColorSpace(colorModel color.Model) (string, bool, error) {
	switch colorModel {
	case color.GrayModel:
		return "/DeviceGray", false, nil
	case color.YCbCrModel, color.RGBAModel:
		return "/DeviceRGB", false, nil
	case color.CMYKModel:
		return "/DeviceCMYK", true, nil
	default:
		return "", false, fmt.Errorf("unsupported JPEG color model")
	}
}

type pdfBuilder struct {
	buffer  bytes.Buffer
	offsets []int
}

func newPDFBuilder() *pdfBuilder {
	builder := &pdfBuilder{}
	builder.buffer.WriteString("%PDF-1.4\n%\xe2\xe3\xcf\xd3\n")
	builder.offsets = append(builder.offsets, 0)
	return builder
}

func (b *pdfBuilder) addObject(body []byte) int {
	id := len(b.offsets)
	b.offsets = append(b.offsets, b.buffer.Len())
	fmt.Fprintf(&b.buffer, "%d 0 obj\n", id)
	b.buffer.Write(body)
	b.buffer.WriteString("\nendobj\n")
	return id
}

func (b *pdfBuilder) addStreamObject(entries string, stream []byte) int {
	var body bytes.Buffer
	if entries == "" {
		fmt.Fprintf(&body, "<< /Length %d >>\n", len(stream))
	} else {
		fmt.Fprintf(&body, "<< %s /Length %d >>\n", entries, len(stream))
	}
	body.WriteString("stream\n")
	body.Write(stream)
	body.WriteString("\nendstream")
	return b.addObject(body.Bytes())
}

func (b *pdfBuilder) finish(infoID int) []byte {
	xrefOffset := b.buffer.Len()
	fmt.Fprintf(&b.buffer, "xref\n0 %d\n", len(b.offsets))
	b.buffer.WriteString("0000000000 65535 f \n")
	for id := 1; id < len(b.offsets); id++ {
		fmt.Fprintf(&b.buffer, "%010d 00000 n \n", b.offsets[id])
	}
	fmt.Fprintf(
		&b.buffer,
		"trailer\n<< /Size %d /Root 1 0 R /Info %d 0 R >>\nstartxref\n%d\n%%%%EOF\n",
		len(b.offsets), infoID, xrefOffset,
	)
	return b.buffer.Bytes()
}

func buildImagePDF(pages []pdfPageImage, dpi int, title string) []byte {
	builder := newPDFBuilder()
	builder.addObject([]byte("<< /Type /Catalog /Pages 2 0 R >>"))
	builder.addObject(pagesObject(pages))
	for _, page := range pages {
		addImagePage(builder, page, dpi)
	}
	infoID := builder.addObject([]byte(fmt.Sprintf(
		"<< /Title (%s) /Creator (Scanbox) /Producer (Scanbox) >>",
		escapePDFString(title),
	)))
	return builder.finish(infoID)
}

func pagesObject(pages []pdfPageImage) []byte {
	kids := make([]string, len(pages))
	for index := range pages {
		kids[index] = fmt.Sprintf("%d 0 R", 3+3*index)
	}
	return []byte(fmt.Sprintf(
		"<< /Type /Pages /Kids [%s] /Count %d >>",
		strings.Join(kids, " "), len(pages),
	))
}

func addImagePage(builder *pdfBuilder, page pdfPageImage, dpi int) {
	pageID := len(builder.offsets)
	contentID := pageID + 1
	imageID := pageID + 2
	width, height := pageDimensions(page, dpi)
	pageBody := fmt.Sprintf(
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 %s %s] "+
			"/Resources << /ProcSet [/PDF /ImageB /ImageC /ImageI] "+
			"/XObject << /Im0 %d 0 R >> >> /Contents %d 0 R >>",
		width, height, imageID, contentID,
	)
	builder.addObject([]byte(pageBody))
	content := fmt.Sprintf("q %s 0 0 %s 0 0 cm /Im0 Do Q\n", width, height)
	builder.addStreamObject("", []byte(content))
	builder.addStreamObject(imageObjectEntries(page), page.data)
}

func pageDimensions(page pdfPageImage, dpi int) (string, string) {
	width := float64(page.width) / float64(dpi) * 72
	height := float64(page.height) / float64(dpi) * 72
	return formatPDFNumber(width), formatPDFNumber(height)
}

func formatPDFNumber(value float64) string {
	return strconv.FormatFloat(value, 'f', 4, 64)
}

func imageObjectEntries(page pdfPageImage) string {
	invert := ""
	if page.invert {
		invert = " /Decode [1 0 1 0 1 0 1 0]"
	}
	return fmt.Sprintf(
		"/Type /XObject /Subtype /Image /Width %d /Height %d "+
			"/ColorSpace %s /BitsPerComponent 8%s /Filter /DCTDecode",
		page.width, page.height, page.colorSpace, invert,
	)
}

func escapePDFString(value string) string {
	var builder strings.Builder
	for index := 0; index < len(value); index++ {
		char := value[index]
		switch {
		case char == '\\' || char == '(' || char == ')':
			builder.WriteByte('\\')
			builder.WriteByte(char)
		case char < 0x20 || char > 0x7e:
			fmt.Fprintf(&builder, "\\%03o", char)
		default:
			builder.WriteByte(char)
		}
	}
	return builder.String()
}

func mergePDFs(pagePDFs []string, workDir string) ([]byte, error) {
	mergedPath := filepath.Join(workDir, "merged.pdf")
	conf := model.NewStatelessConfiguration()
	if err := api.MergeCreateFile(context.Background(), pagePDFs, mergedPath, false, conf); err != nil {
		return nil, pipelineErrorf("Could not assemble PDF from pages: %v", err)
	}
	data, err := os.ReadFile(mergedPath)
	if err != nil {
		return nil, pipelineErrorf("Could not assemble PDF from pages: %v", err)
	}
	return data, nil
}
