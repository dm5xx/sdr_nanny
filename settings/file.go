// Package settings describes the options of SDR-Nanny for the window and edits sdr-nanny.conf without losing the
// comments in it.
package settings

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// File is the text of a configuration file, line by line.
type File struct{ lines []string }

// Parse accepts any text; lines it does not understand are kept as they are.
func Parse(text string) *File {
	text = strings.ReplaceAll(strings.TrimPrefix(text, "\ufeff"), "\r\n", "\n")
	text = strings.TrimRight(text, "\n")
	if text == "" {
		return &File{}
	}
	f := &File{lines: strings.Split(text, "\n")}
	for i, l := range f.lines {
		if k, v, c, ok := split(l); ok && Name(k) != k {
			f.lines[i] = line(Name(k), v, c)
		}
	}
	return f
}

// renamed are options of version 3.13 that have another name now.
var renamed = map[string]string{"flexradio-bridge": "openwebrx-server", "flexradio-bridge-port": "openwebrx-server-port", "flexradio-bridge-users": "openwebrx-server-users"}

// Name is the present name of an option.
func Name(key string) string {
	if n := renamed[key]; n != "" {
		return n
	}
	return key
}

// Load reads a file; a missing one is empty.
func Load(path string) (*File, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return &File{}, nil
	}
	if err != nil {
		return nil, err
	}
	return Parse(string(b)), nil
}

// split takes "key = value # comment" apart; ok is false for anything else.
func split(l string) (key, value, comment string, ok bool) {
	if i := strings.IndexByte(l, '#'); i >= 0 {
		l, comment = l[:i], l[i:]
	}
	k, v, ok := strings.Cut(l, "=")
	k = strings.TrimSpace(k)
	if !ok || k == "" || strings.ContainsAny(k, " \t") {
		return "", "", "", false
	}
	return k, strings.TrimSpace(v), comment, true
}

// Values returns what is switched on. If a key is repeated, the last line wins, as in the program itself.
func (f *File) Values() map[string]string {
	m := map[string]string{}
	for _, l := range f.lines {
		if k, v, _, ok := split(l); ok {
			m[k] = v
		}
	}
	return m
}

func line(key, value, comment string) string {
	l := key + " = " + value
	if comment != "" {
		l = fmt.Sprintf("%-24s %s", l, comment)
	}
	return l
}

// Set writes one value: into its line, else into the first commented-out line of that key, else at the end.
func (f *File) Set(key, value string) error {
	if strings.ContainsAny(value, "#\r\n") {
		return fmt.Errorf("%s: das Zeichen # und Zeilenumbrüche sind in Werten nicht möglich", key)
	}
	value = strings.TrimSpace(value)
	done := false
	for i, l := range f.lines {
		if k, _, c, ok := split(l); ok && k == key {
			f.lines[i] = line(key, value, c)
			done = true
		}
	}
	if done {
		return nil
	}
	for i, l := range f.lines {
		if t := strings.TrimSpace(l); strings.HasPrefix(t, "#") {
			if k, _, c, ok := split(strings.TrimSpace(t[1:])); ok && k == key {
				f.lines[i] = line(key, value, c)
				return nil
			}
		}
	}
	f.lines = append(f.lines, line(key, value, ""))
	return nil
}

// Unset comments every line of a key out, so that the default applies.
func (f *File) Unset(key string) {
	for i, l := range f.lines {
		if k, _, _, ok := split(l); ok && k == key {
			f.lines[i] = "#" + strings.TrimSpace(l)
		}
	}
}

// Unknown lists the lines the program would refuse.
func (f *File) Unknown(known map[string]string) (l []string) {
	f.eachUnknown(known, func(i int) { l = append(l, strings.TrimSpace(f.lines[i])) })
	return
}

// Disable comments these lines out.
func (f *File) Disable(known map[string]string) {
	f.eachUnknown(known, func(i int) { f.lines[i] = "#" + strings.TrimSpace(f.lines[i]) })
}

func (f *File) eachUnknown(known map[string]string, do func(i int)) {
	for i, l := range f.lines {
		if l, _, _ = strings.Cut(l, "#"); strings.TrimSpace(l) == "" {
			continue
		}
		k, _, _, ok := split(l)
		if _, is := known[k]; !ok || !is || k == "config" {
			do(i)
		}
	}
}

// Text uses Windows line ends: the file is meant for the Windows editor, too.
func (f *File) Text() string {
	if len(f.lines) == 0 {
		return ""
	}
	return strings.Join(f.lines, "\r\n") + "\r\n"
}

// Save checks the new text in a file beside the old one and only then replaces it.
func (f *File) Save(path string, check func(path string) error) error {
	tmp := path + ".neu"
	defer os.Remove(tmp)
	w, err := os.Create(tmp)
	if err != nil {
		return blocked(path, err)
	}
	_, err = w.WriteString(f.Text())
	if err == nil {
		err = w.Sync() // else a power failure after the rename could leave an empty file
	}
	if err = errors.Join(err, w.Close()); err != nil {
		return err
	}
	if check != nil {
		if err := check(tmp); err != nil {
			return errors.New(strings.ReplaceAll(err.Error(), tmp, path))
		}
	}
	if err := os.Rename(tmp, path); err != nil {
		return blocked(path, err)
	}
	return nil
}

// blocked explains a refused write. The ransomware protection of Windows answers
// "file not found" when an unknown program creates a file in Documents or on the desktop.
func blocked(path string, err error) error {
	switch {
	case errors.Is(err, os.ErrNotExist):
		return fmt.Errorf("Windows lässt das Programm in %s nicht schreiben. Den ganzen Ordner des Programms an einen anderen Ort legen, zum Beispiel C:\\sdr-nanny, "+
			"oder sdr-nanny-engine.exe im Ransomware-Schutz von Windows zulassen. (%w)", filepath.Dir(path), err)
	case errors.Is(err, os.ErrPermission):
		return fmt.Errorf("%s lässt sich nicht schreiben: Datei oder Ordner ist schreibgeschützt, in einem anderen Programm geöffnet "+
			"oder vom Ransomware-Schutz von Windows gesperrt. (%w)", path, err)
	}
	return fmt.Errorf("%s lässt sich nicht schreiben: %w", path, err)
}

// Normal makes the spellings of a switch comparable; def is the default of that option.
func Normal(value, def string) string {
	if def == "true" || def == "false" {
		switch strings.ToLower(value) {
		case "1", "t", "true":
			return "true"
		case "0", "f", "false":
			return "false"
		}
	}
	return value
}

// Apply writes changes into the file. What equals the default is commented out, so that the file stays readable.
// An empty text also means the default, except where empty has a meaning of its own (web: off).
func (f *File) Apply(changes, defaults map[string]string) error {
	for k, v := range changes {
		def, known := defaults[k]
		if !known {
			return fmt.Errorf("unbekannte Einstellung %q", k)
		}
		if v = strings.TrimSpace(v); v == def || v == "" && k != "web" {
			f.Unset(k)
		} else if err := f.Set(k, v); err != nil {
			return err
		}
	}
	return nil
}
