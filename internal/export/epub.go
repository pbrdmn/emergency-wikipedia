package export

import (
	"archive/zip"
	"bytes"
	"fmt"
	"html"
	"strings"
	"time"

	"github.com/pbrdmn/emergency-wikipedia/internal/model"
)

// RenderEPUB builds a minimal EPUB containing the given articles.
func RenderEPUB(name string, articles []model.Article) ([]byte, error) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)

	// The mimetype entry must be first and uncompressed.
	mw, err := zw.CreateHeader(&zip.FileHeader{Name: "mimetype", Method: zip.Store})
	if err != nil {
		return nil, err
	}
	_, _ = mw.Write([]byte("application/epub+zip"))

	write := func(path, content string) error {
		w, err := zw.Create(path)
		if err != nil {
			return err
		}
		_, err = w.Write([]byte(content))
		return err
	}
	if err := write("META-INF/container.xml", `<?xml version="1.0"?><container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container"><rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles></container>`); err != nil {
		return nil, err
	}
	if err := write("OEBPS/style.css", `body{font-family:serif;line-height:1.55;margin:5%}h1,h2,h3{font-family:sans-serif}.attribution{font-size:.8em;color:#555;border-top:1px solid #ccc;margin-top:2em;padding-top:1em}`); err != nil {
		return nil, err
	}

	var manifest, spine, nav strings.Builder
	nav.WriteString(`<?xml version="1.0" encoding="utf-8"?><html xmlns="http://www.w3.org/1999/xhtml"><head><title>Contents</title></head><body><nav epub:type="toc" xmlns:epub="http://www.idpf.org/2007/ops"><h1>` + html.EscapeString(name) + `</h1><ol>`)
	for i, a := range articles {
		id := fmt.Sprintf("article%d", i+1)
		file := id + ".xhtml"
		fmt.Fprintf(&manifest, `<item id="%s" href="%s" media-type="application/xhtml+xml"/>`, id, file)
		fmt.Fprintf(&spine, `<itemref idref="%s"/>`, id)
		fmt.Fprintf(&nav, `<li><a href="%s">%s</a></li>`, file, html.EscapeString(a.Title))
		body := `<h1>` + html.EscapeString(a.Title) + `</h1>` + a.HTML + `<p class="attribution">From <a href="` + html.EscapeString(a.SourceURL) + `">Wikipedia</a>. Text CC BY-SA 4.0.</p>`
		page := `<?xml version="1.0" encoding="utf-8"?><html xmlns="http://www.w3.org/1999/xhtml"><head><title>` + html.EscapeString(a.Title) + `</title><link rel="stylesheet" href="style.css"/></head><body>` + body + `</body></html>`
		if err := write("OEBPS/"+file, page); err != nil {
			return nil, err
		}
	}
	nav.WriteString(`</ol></nav></body></html>`)
	if err := write("OEBPS/nav.xhtml", nav.String()); err != nil {
		return nil, err
	}
	opf := `<?xml version="1.0" encoding="utf-8"?><package xmlns="http://www.idpf.org/2007/opf" version="3.0" unique-identifier="id"><metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:identifier id="id">` + html.EscapeString(name) + `</dc:identifier><dc:title>` + html.EscapeString(name) + `</dc:title><dc:language>en</dc:language><meta property="dcterms:modified">` + time.Now().UTC().Format("2006-01-02T15:04:05Z") + `</meta></metadata><manifest><item id="nav" href="nav.xhtml" media-type="application/xhtml+xml" properties="nav"/><item id="css" href="style.css" media-type="text/css"/>` + manifest.String() + `</manifest><spine>` + spine.String() + `</spine></package>`
	if err := write("OEBPS/content.opf", opf); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
