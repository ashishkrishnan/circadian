package web

import (
	"io/fs"
	"regexp"
	"strings"
	"testing"
)

var imported = regexp.MustCompile(`from '\./([a-z]+\.js)'`)

func TestPagesAreComplete(t *testing.T) {
	pages := FS()
	index, err := fs.ReadFile(pages, "index.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`href="/app.css"`, `src="/js/app.js"`, `href="/icon.svg"`} {
		if !strings.Contains(string(index), want) {
			t.Errorf("index.html lacks %s", want)
		}
	}
	if strings.Contains(string(index), "style=") || strings.Contains(string(index), "<style") {
		t.Error("index.html has inline styles, which the content security policy forbids")
	}
	if _, err := fs.Stat(pages, "icon.svg"); err != nil {
		t.Error("icon.svg is missing")
	}
	css, err := fs.ReadFile(pages, "app.css")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range regexp.MustCompile(`url\("/([^"]+)"\)`).FindAllStringSubmatch(string(css), -1) {
		if _, err := fs.Stat(pages, m[1]); err != nil {
			t.Errorf("app.css uses %s, which is missing", m[1])
		}
	}
	if !strings.Contains(string(css), `font-family: "Roboto"`) || strings.Contains(string(css), "http") {
		t.Error("app.css must define Roboto from the embedded files and load nothing from elsewhere")
	}
	scripts, err := fs.Glob(pages, "js/*.js")
	if err != nil || len(scripts) == 0 {
		t.Fatalf("scripts = %v, %v", scripts, err)
	}
	for _, name := range scripts {
		data, err := fs.ReadFile(pages, name)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range imported.FindAllStringSubmatch(string(data), -1) {
			if _, err := fs.Stat(pages, "js/"+m[1]); err != nil {
				t.Errorf("%s imports %s, which is missing", name, m[1])
			}
		}
		if strings.Contains(string(data), "setAttribute('style'") || strings.Contains(string(data), "style: ") {
			t.Errorf("%s sets a style attribute, which the content security policy forbids", name)
		}
		if strings.Contains(string(data), "innerHTML") {
			t.Errorf("%s uses innerHTML; build elements instead", name)
		}
	}
}
