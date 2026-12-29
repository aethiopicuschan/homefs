package server

import (
	"io"
	"mime"
	"net/http"
	"path"
	"strings"

	"github.com/aethiopicuschan/homefs/internal/storage"
)

// downloadCSP is applied to every download so that a file opened in the
// browser can never run scripts in the HomeFS origin.
const downloadCSP = "sandbox; default-src 'none'; style-src 'unsafe-inline'; img-src 'self'; media-src 'self'"

const textPlain = "text/plain; charset=utf-8"

// inlineTypes lists the media types served inline when inline=1 is requested.
// SVG is deliberately absent from the image types: it can contain scripts.
var inlineTypes = map[string]string{
	".png":  "image/png",
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".gif":  "image/gif",
	".webp": "image/webp",
	".avif": "image/avif",
	".bmp":  "image/bmp",
	".ico":  "image/x-icon",
	".mp4":  "video/mp4",
	".m4v":  "video/mp4",
	".webm": "video/webm",
	".mov":  "video/quicktime",
	".ogv":  "video/ogg",
	".mp3":  "audio/mpeg",
	".m4a":  "audio/mp4",
	".aac":  "audio/aac",
	".wav":  "audio/wav",
	".ogg":  "audio/ogg",
	".oga":  "audio/ogg",
	".opus": "audio/ogg",
	".flac": "audio/flac",
	".pdf":  "application/pdf",
}

// textExtensions are served as text/plain when displayed inline. The list
// matches the files the web UI previews as text.
var textExtensions = map[string]bool{}

// textNames are extension-less (or dot) file names treated as text.
var textNames = map[string]bool{
	"readme": true, "license": true, "makefile": true, "dockerfile": true,
	"changelog": true, ".gitignore": true, ".dockerignore": true, ".editorconfig": true,
}

func init() {
	for ext := range strings.FieldsSeq(`txt md markdown log csv tsv rst tex srt vtt nfo
		go js mjs ts jsx tsx py rb rs c h cc cpp hpp java kt swift sh bash zsh fish ps1
		php pl lua sql html htm css scss xml json yaml yml toml ini conf cfg mod sum diff
		patch env vue svelte svg`) {
		textExtensions["."+ext] = true
	}
}

// inlineType returns the Content-Type for displaying name inline, or "" if
// the file must not be displayed inline.
func inlineType(name string) string {
	ext := strings.ToLower(path.Ext(name))
	if t, ok := inlineTypes[ext]; ok {
		return t
	}
	if textExtensions[ext] || textNames[strings.ToLower(name)] {
		return textPlain
	}
	return ""
}

// attachmentType returns the Content-Type for downloading name.
func attachmentType(name string) string {
	if t := inlineType(name); t != "" && t != textPlain {
		return t
	}
	if t := mime.TypeByExtension(strings.ToLower(path.Ext(name))); t != "" {
		return t
	}
	return "application/octet-stream"
}

// contentDisposition builds a Content-Disposition header value with an ASCII
// fallback filename and an RFC 5987 UTF-8 filename*.
func contentDisposition(disposition, name string) string {
	var ascii, ext strings.Builder
	for _, r := range name {
		if r >= 0x20 && r < 0x7f && r != '"' && r != '\\' {
			ascii.WriteRune(r)
		} else {
			ascii.WriteByte('_')
		}
	}
	const hex = "0123456789ABCDEF"
	for i := range len(name) {
		c := name[i]
		if isAttrChar(c) {
			ext.WriteByte(c)
		} else {
			ext.WriteByte('%')
			ext.WriteByte(hex[c>>4])
			ext.WriteByte(hex[c&0xf])
		}
	}
	return disposition + `; filename="` + ascii.String() + `"; filename*=UTF-8''` + ext.String()
}

// isAttrChar reports whether c is an RFC 5987 attr-char.
func isAttrChar(c byte) bool {
	switch {
	case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z', '0' <= c && c <= '9':
		return true
	}
	return strings.IndexByte("!#$&+-.^_`|~", c) >= 0
}

func (s *Server) handleDownload(w http.ResponseWriter, r *http.Request) {
	st := userStorage(r)
	q := r.URL.Query()
	p := q.Get("path")
	e, err := st.Stat(p)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	h := w.Header()
	h.Set("Content-Security-Policy", downloadCSP)
	h.Set("Cache-Control", "private, no-cache")
	if e.IsDir {
		s.downloadZip(w, r, e)
		return
	}

	f, e, err := st.OpenFile(p)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	defer f.Close()
	serveFile(w, r, f, e, q.Get("inline") == "1")
}

// serveFile sends the regular file f described by e, as an attachment or,
// if inline is set and the type is safe to display, inline. Range and
// conditional requests are supported. The caller sets the download CSP.
func serveFile(w http.ResponseWriter, r *http.Request, f io.ReadSeeker, e storage.Entry, inline bool) {
	disposition, ctype := "attachment", attachmentType(e.Name)
	if inline {
		if t := inlineType(e.Name); t != "" {
			disposition, ctype = "inline", t
		}
	}
	h := w.Header()
	h.Set("Content-Type", ctype)
	h.Set("Content-Disposition", contentDisposition(disposition, e.Name))
	http.ServeContent(w, r, e.Name, e.ModTime, f)
}

func (s *Server) downloadZip(w http.ResponseWriter, r *http.Request, e storage.Entry) {
	st := userStorage(r)
	name := e.Name
	if name == "" {
		name = "homefs"
	}
	h := w.Header()
	h.Set("Content-Type", "application/zip")
	h.Set("Content-Disposition", contentDisposition("attachment", name+".zip"))
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	w.WriteHeader(http.StatusOK)
	if err := st.WriteZip(w, e.Path); err != nil {
		// Headers are already sent; abort the connection so that the client
		// sees a truncated (invalid) archive instead of a seemingly complete one.
		if r.Context().Err() == nil {
			s.logger.ErrorContext(r.Context(), "zip download failed", "path", e.Path, "error", err)
		}
		panic(http.ErrAbortHandler)
	}
}
