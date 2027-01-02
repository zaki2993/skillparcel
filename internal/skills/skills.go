// Package skills reads skill folders, checks them against the Agent Skills
// specification, and installs approved copies.
package skills

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	"go.yaml.in/yaml/v4"
)

// Limits for one skill folder. They stop an accidental copy of a large folder.
const (
	maxFiles = 1000
	maxBytes = 50 << 20
)

// File is one entry in a skill folder.
type File struct {
	Path string // Relative path with forward slashes.
	Dir  bool
	Exec bool // The file has an execute bit.
	Data []byte
}

// Skill is a checked skill folder, read into memory. Skillparcel installs
// these exact bytes, so a later change to the folder cannot slip in.
type Skill struct {
	Name        string
	Description string
	Source      string   // Absolute path of the folder, or a GitHub URL.
	Revision    string   // Commit of a GitHub source. Empty for a folder.
	Depends     []string // Normalized dependency names declared in SKILL.md.
	Files       []File
	Hash        string // SHA-256 of Files.
}

// Script reports whether f is a script: an executable file or a file under scripts/.
func (f File) Script() bool {
	return !f.Dir && (f.Exec || strings.HasPrefix(f.Path, "scripts/"))
}

var namePattern = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// ValidName reports whether name is a valid skill name.
func ValidName(name string) bool {
	return len(name) <= 64 && namePattern.MatchString(name)
}

// Read reads the skill in dir and checks it against the Agent Skills
// specification. The error lists each problem on its own line.
func Read(dir string) (*Skill, error) {
	return readSkill(dir, true)
}

// ReadSource reads the skill in dir and runs every check in Read except
// requiring the folder basename to match SKILL.md's name. Use it when reading
// a skill directly from a repository checkout whose folder name differs from
// its declared skill name.
func ReadSource(dir string) (*Skill, error) {
	return readSkill(dir, false)
}

func readSkill(dir string, requireFolderMatch bool) (*Skill, error) {
	source, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(source)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%s is not a folder", source)
	}
	files, err := readTree(source)
	if err != nil {
		return nil, err
	}

	var skillMD *File
	for i := range files {
		if files[i].Path == "SKILL.md" && !files[i].Dir {
			skillMD = &files[i]
		}
	}
	if skillMD == nil {
		return nil, errors.New("the folder has no SKILL.md file")
	}
	header, err := frontmatter(skillMD.Data)
	if err != nil {
		return nil, err
	}

	var problems []error
	folder := filepath.Base(source)
	switch name := header.Name; {
	case name == "":
		problems = append(problems, errors.New("SKILL.md has no name"))
	case len(name) > 64:
		problems = append(problems, fmt.Errorf("the name %q is longer than 64 characters", name))
	case !namePattern.MatchString(name):
		problems = append(problems, fmt.Errorf("the name %q may only use a-z, 0-9, and single hyphens between them", name))
	case requireFolderMatch && name != folder:
		problems = append(problems, fmt.Errorf("the name %q must match the folder name %q", name, folder))
	}
	switch n := utf8.RuneCountInString(header.Description); {
	case strings.TrimSpace(header.Description) == "":
		problems = append(problems, errors.New("SKILL.md has no description"))
	case n > 1024:
		problems = append(problems, fmt.Errorf("the description has %d characters, more than 1024", n))
	}
	if n := utf8.RuneCountInString(header.Compatibility); n > 500 {
		problems = append(problems, fmt.Errorf("the compatibility field has %d characters, more than 500", n))
	}
	if len(problems) > 0 {
		return nil, errors.Join(problems...)
	}

	return &Skill{
		Name:        header.Name,
		Description: strings.TrimSpace(header.Description),
		Source:      source,
		Depends:     DeclaredDepNames(header.Name, skillMD.Data),
		Files:       files,
		Hash:        hash(files),
	}, nil
}

// Name returns the valid name in dir/SKILL.md, or "" if it has none.
func Name(dir string) string {
	path := filepath.Join(dir, "SKILL.md")
	// Read only a real file, and only its start, where the header is.
	if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() {
		return ""
	}
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 64<<10))
	if err != nil {
		return ""
	}
	header, err := frontmatter(data)
	if err != nil || len(header.Name) > 64 || !namePattern.MatchString(header.Name) {
		return ""
	}
	return header.Name
}

// header holds the fields that Skillparcel checks. Other fields are not
// parsed, so a value in an unusual form does not stop an install.
type header struct {
	Name          string `yaml:"name"`
	Description   string `yaml:"description"`
	Compatibility string `yaml:"compatibility"`
}

// ParseFrontmatter extracts trimmed name and description fields from SKILL.md
// frontmatter. It returns empty strings if the header is missing or invalid.
func ParseFrontmatter(data []byte) (name, description string) {
	h, err := frontmatter(data)
	if err != nil {
		return "", ""
	}
	return strings.TrimSpace(h.Name), strings.TrimSpace(h.Description)
}

// frontmatter parses the YAML header between the --- lines at the start of SKILL.md.
func frontmatter(data []byte) (header, error) {
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	if strings.TrimRight(lines[0], " \t") != "---" {
		return header{}, errors.New("SKILL.md must start with a YAML header between --- lines")
	}
	for i := 1; i < len(lines); i++ {
		if strings.TrimRight(lines[i], " \t") == "---" {
			var h header
			if err := yaml.Unmarshal([]byte(strings.Join(lines[1:i], "\n")), &h); err != nil {
				return header{}, fmt.Errorf("the YAML header in SKILL.md is not valid: %v", err)
			}
			return h, nil
		}
	}
	return header{}, errors.New("the YAML header in SKILL.md has no closing --- line")
}

// readTree reads every folder and file under root. It refuses links and
// special files, so a copy can never reach outside the skill folder.
func readTree(root string) ([]File, error) {
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, err
	}
	var files []File
	total := 0
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == root {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if len(files) == maxFiles {
			return fmt.Errorf("the folder has more than %d files", maxFiles)
		}
		switch {
		case d.Type()&fs.ModeSymlink != 0:
			return fmt.Errorf("%s is a link. Skillparcel copies only real files", rel)
		case d.IsDir():
			files = append(files, File{Path: rel, Dir: true})
		case d.Type().IsRegular():
			info, err := d.Info()
			if err != nil {
				return err
			}
			if total += int(info.Size()); total > maxBytes {
				return fmt.Errorf("the folder is larger than %d MB", maxBytes>>20)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			files = append(files, File{Path: rel, Exec: info.Mode()&0o111 != 0, Data: data})
		default:
			return fmt.Errorf("%s is not a regular file", rel)
		}
		return nil
	})
	return files, err
}

// hash returns the SHA-256 of the paths, types, execute bits, and contents.
func hash(files []File) string {
	h := sha256.New()
	for _, f := range files {
		if f.Dir {
			fmt.Fprintf(h, "d %q\n", f.Path)
			continue
		}
		fmt.Fprintf(h, "f %q %t %d\n", f.Path, f.Exec, len(f.Data))
		h.Write(f.Data)
	}
	return hex.EncodeToString(h.Sum(nil))
}
