package main

import (
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// Bookkeeping only. Neither the browser tag nor its stored digest is a login
// credential. Session and messaging IDs are still fresh on every login.
type visitorBook struct {
	path    string
	names   map[string]string
	unsaved bool
}

func loadVisitors(dir string) visitorBook {
	path := filepath.Join(dir, configName)
	doc, err := readDocument(path)
	return visitorBook{path: path, names: doc.Devices, unsaved: err != nil}
}

// Called under s.mu after PIN verification. Never reuse an existing folder for
// an unknown browser, even after moving the EXE without its device book.
func (s *share) visitorName(r *http.Request) (string, string) {
	book := &s.visitors
	if book.names == nil {
		book.names = make(map[string]string)
	}
	digest := func(id string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(id))) }
	if c, err := r.Cookie("airtoss-visitor"); err == nil {
		if name := book.names[digest(c.Value)]; validName(name) {
			if book.unsaved {
				book.persist()
			}
			return name, c.Value
		}
	}
	id := rand.Text()
	used := map[string]bool{}
	for _, name := range book.names {
		used[name] = true
	}
	for _, v := range s.sessions {
		used[v.Name] = true
	}
	base := deviceName(r.UserAgent())
	name := base
	for i := 2; ; i++ {
		if !used[name] {
			_, err := os.Lstat(filepath.Join(s.base, name))
			if os.IsNotExist(err) {
				break
			}
			if err != nil {
				name = base + "-" + id[:10]
				break
			}
		}
		name = fmt.Sprintf("%s %d", base, i)
	}
	book.names[digest(id)] = name
	book.persist()
	return name, id
}

func (book *visitorBook) persist() {
	book.unsaved = book.path != "" && updateDocument(book.path, func(doc *configDocument) { doc.Devices = book.names }) != nil
}

// Keep the selected relative path and dropped folder structure under the
// device. The selected path may already be inside this device's folder.
func uploadDirectory(device, selected, sub string) string {
	first, _, _ := strings.Cut(selected, "/")
	dir := device
	if strings.EqualFold(first, device) {
		dir = selected
	} else if selected != "" {
		dir += "/" + selected
	}
	if sub != "" {
		dir += "/" + sub
	}
	return dir
}
