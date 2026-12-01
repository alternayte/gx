// Package icons pins an icon set and generates one .gx component per icon
// (REQ-STY-06). Packs come from Iconify JSON and are pinned by sha256 in
// gx.lock.
package icons

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/alternayte/gx/internal/gxconfig"
)

// DefaultBaseURL is the Iconify JSON pack root.
const DefaultBaseURL = "https://raw.githubusercontent.com/iconify/icon-sets/master/json"

// Pack is one Iconify JSON pack.
type Pack struct {
	Prefix  string           `json:"prefix"`
	Width   float64          `json:"width"`
	Height  float64          `json:"height"`
	Icons   map[string]Icon  `json:"icons"`
	Aliases map[string]Alias `json:"aliases"`
}

// Icon is one icon of a pack.
type Icon struct {
	Body string `json:"body"`
}

// Alias points at another icon of the pack.
type Alias struct {
	Parent string `json:"parent"`
}

// Entry is the gx.lock pin of one set.
type Entry struct {
	Version string `json:"version"`
	SHA256  string `json:"sha256"`
}

// Options configure one pin run.
type Options struct {
	// Dir is the module root.
	Dir string
	// Set is the icon set name, for example "lucide".
	Set string
	// Version is the pinned version label.
	Version string
	// Out is the output package directory, relative to Dir. The default is
	// ui/icons/<set>.
	Out string
	// BaseURL overrides the pack root.
	BaseURL string
	// Client is the HTTP client.
	Client *http.Client
	// Only names the icons to write. With none, Pin writes the icons that
	// the output folder already holds, or the full set when it holds none.
	Only []string
}

// Pin fetches the pack, pins its sha256 in gx.lock and writes one .gx file
// per icon (REQ-STY-06). The .gx files of the output folder are the
// selection: with Only, Pin writes those icons; with none, it writes the
// icons that the folder already holds, so a version bump keeps the
// selection, or the full set when the folder holds no icon.
func Pin(ctx context.Context, opt Options) error {
	if opt.Set == "" || opt.Version == "" {
		return fmt.Errorf("icons: set and version are required")
	}
	pack, sum, err := opt.load(ctx)
	if err != nil {
		return err
	}
	names := opt.Only
	if len(names) == 0 {
		names = present(pack, opt.outDir())
	}
	if len(names) == 0 {
		names = sortedNames(pack)
	}
	if err := opt.write(pack, names); err != nil {
		return err
	}
	return saveLock(opt.Dir, opt.Set, Entry{Version: opt.Version, SHA256: sum})
}

// Add writes the named icons from the pack that gx.lock pins (REQ-STY-06).
// The pack must have the sha256 of the pin.
func Add(ctx context.Context, opt Options) error {
	if opt.Set == "" || len(opt.Only) == 0 {
		return fmt.Errorf("icons: set and icon names are required")
	}
	pins, err := readLock(opt.Dir)
	if err != nil {
		return err
	}
	entry, ok := pins[opt.Set]
	if !ok {
		return fmt.Errorf("icons: gx.lock pins no set %s; run gx icons pin %s@<version> first", opt.Set, opt.Set)
	}
	opt.Version = entry.Version
	pack, _, err := opt.load(ctx)
	if err != nil {
		return err
	}
	return opt.write(pack, opt.Only)
}

// outDir returns the output package directory.
func (opt Options) outDir() string {
	out := opt.Out
	if out == "" {
		out = filepath.Join("ui", "icons", opt.Set)
	}
	if !filepath.IsAbs(out) {
		out = filepath.Join(opt.Dir, out)
	}
	return out
}

// load reads the vendored pack or fetches it, and checks its sha256 against
// gx.lock. It returns the pack and its sha256.
func (opt Options) load(ctx context.Context) (Pack, string, error) {
	vendored := filepath.Join(opt.Dir, ".gx", "vendor", "icons", opt.Set+".json")
	var data []byte
	if vendoredData, err := os.ReadFile(vendored); err == nil {
		// A vendored pack works with the network off (REQ-STY-12).
		data = vendoredData
	} else {
		url, err := opt.packURL()
		if err != nil {
			return Pack{}, "", err
		}
		client := opt.Client
		if client == nil {
			client = &http.Client{Timeout: 5 * time.Minute}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return Pack{}, "", err
		}
		resp, err := client.Do(req)
		if err != nil {
			return Pack{}, "", fmt.Errorf("icons: fetch %s: %w", url, err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return Pack{}, "", fmt.Errorf("icons: fetch %s: %s", url, resp.Status)
		}
		data, err = io.ReadAll(resp.Body)
		if err != nil {
			return Pack{}, "", err
		}
	}
	sum := sha256.Sum256(data)
	hexSum := hex.EncodeToString(sum[:])
	if err := checkPin(opt.Dir, opt.Set, opt.Version, hexSum); err != nil {
		return Pack{}, "", err
	}
	var pack Pack
	if err := json.Unmarshal(data, &pack); err != nil {
		return Pack{}, "", fmt.Errorf("icons: parse pack %s: %w", opt.Set, err)
	}
	if len(pack.Icons) == 0 {
		return Pack{}, "", fmt.Errorf("icons: pack %s holds no icons", opt.Set)
	}
	return pack, hexSum, nil
}

// present returns the icons of the pack that the folder holds a .gx file of.
func present(pack Pack, dir string) []string {
	var names []string
	for _, name := range sortedNames(pack) {
		if _, err := os.Stat(filepath.Join(dir, goName(name)+".gx")); err == nil {
			names = append(names, name)
		}
	}
	return names
}

// write writes one .gx file for each named icon. An unknown name fails
// before any file is written.
func (opt Options) write(pack Pack, names []string) error {
	var unknown []string
	for _, name := range names {
		if _, ok := pack.body(name); !ok {
			unknown = append(unknown, name)
		}
	}
	if len(unknown) > 0 {
		return fmt.Errorf("icons: the set %s has no icon %s", opt.Set, strings.Join(unknown, ", "))
	}
	outDir := opt.outDir()
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return err
	}
	for _, name := range names {
		body, _ := pack.body(name)
		if !validBody(body) {
			continue
		}
		src := renderIcon(opt.Set, name, body)
		path := filepath.Join(outDir, goName(name)+".gx")
		if old, err := os.ReadFile(path); err == nil && string(old) == src {
			continue
		}
		if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// packURL resolves the pack URL: BaseURL, then GX_ICONIFY_BASE, then the
// gx.toml mirror, then the official Iconify root (REQ-STY-12).
func (opt Options) packURL() (string, error) {
	base := opt.BaseURL
	if base == "" {
		base = os.Getenv("GX_ICONIFY_BASE")
	}
	if base == "" {
		cfg, err := gxconfig.Load(opt.Dir)
		if err != nil {
			return "", err
		}
		base = cfg.Mirror("icons")
	}
	if base == "" {
		base = DefaultBaseURL
	}
	if strings.Contains(base, "{set}") {
		return strings.ReplaceAll(base, "{set}", opt.Set), nil
	}
	return strings.TrimSuffix(base, "/") + "/" + opt.Set + ".json", nil
}

// Vendor fetches the pack and stores it in .gx/vendor/icons for offline
// builds (REQ-STY-12).
func Vendor(ctx context.Context, opt Options) (string, error) {
	url, err := opt.packURL()
	if err != nil {
		return "", err
	}
	client := opt.Client
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Minute}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("icons: fetch %s: %w", url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("icons: fetch %s: %s", url, resp.Status)
	}
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	hexSum := hex.EncodeToString(sum[:])
	if err := checkPin(opt.Dir, opt.Set, opt.Version, hexSum); err != nil {
		return "", err
	}
	path := filepath.Join(opt.Dir, ".gx", "vendor", "icons", opt.Set+".json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return "", err
	}
	if err := saveLock(opt.Dir, opt.Set, Entry{Version: opt.Version, SHA256: hexSum}); err != nil {
		return "", err
	}
	return path, nil
}

// body returns the inner markup of an icon, resolving aliases.
func (p Pack) body(name string) (string, bool) {
	if icon, ok := p.Icons[name]; ok {
		return icon.Body, true
	}
	alias, ok := p.Aliases[name]
	if !ok {
		return "", false
	}
	return p.body(alias.Parent)
}

func sortedNames(p Pack) []string {
	seen := map[string]bool{}
	var names []string
	for name := range p.Icons {
		if !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	}
	for name := range p.Aliases {
		if !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

// validBody accepts only markup that cannot break out of the svg.
func validBody(body string) bool {
	if body == "" || strings.Contains(body, "&#") {
		return false
	}
	lower := strings.ToLower(body)
	if strings.Contains(lower, "<script") || strings.Contains(lower, "javascript:") ||
		strings.Contains(lower, "onload") || strings.Contains(lower, "onerror") {
		return false
	}
	return strings.Contains(body, "<")
}

// renderIcon renders one .gx component.
func renderIcon(set, name, body string) string {
	var b strings.Builder
	b.WriteString("// Code generated by gx icons. DO NOT EDIT.\n\n")
	fmt.Fprintf(&b, "package %s\n\n", packageName(set))
	b.WriteString("import \"github.com/alternayte/gx\"\n\n")
	b.WriteString("props {\n")
	b.WriteString("  Label string\n")
	b.WriteString("  Class string\n")
	b.WriteString("}\n\n")
	fmt.Fprintf(&b, "{gx.Icon(%s, gx.IconProps{Label: p.Label, Class: p.Class})}\n", strconv.Quote(body))
	return b.String()
}

// packageName makes a Go package name from a set name.
func packageName(set string) string {
	name := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			return r
		case r >= 'A' && r <= 'Z':
			return r + ('a' - 'A')
		default:
			return -1
		}
	}, set)
	if name == "" || (name[0] >= '0' && name[0] <= '9') {
		return "icons"
	}
	return name
}

// goName makes an exported Go identifier from an icon name.
func goName(name string) string {
	var b strings.Builder
	upper := true
	for _, r := range name {
		switch {
		case r == '-' || r == '_' || r == ' ' || r == '.':
			upper = true
		case r >= 'a' && r <= 'z':
			if upper {
				b.WriteRune(r - ('a' - 'A'))
				upper = false
			} else {
				b.WriteRune(r)
			}
		case r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			b.WriteRune(r)
			upper = false
		}
	}
	out := b.String()
	if out == "" || (out[0] >= '0' && out[0] <= '9') {
		return "Icon" + out
	}
	return out
}

// checkPin fails when gx.lock already pins the same version of the set with
// another hash. A new version gets a new pin.
func checkPin(dir, set, version, sum string) error {
	entries, err := readLock(dir)
	if err != nil {
		return err
	}
	if entry, ok := entries[set]; ok && entry.Version == version && entry.SHA256 != "" && entry.SHA256 != sum {
		return fmt.Errorf("icons: %s sha256 = %s, gx.lock pins %s", set, sum, entry.SHA256)
	}
	return nil
}

// Pinned returns the icon pins of gx.lock (REQ-STY-12).
func Pinned(dir string) (map[string]Entry, error) { return readLock(dir) }

// readLock reads the icons section of gx.lock.
func readLock(dir string) (map[string]Entry, error) {
	path := filepath.Join(dir, "gx.lock")
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]Entry{}, nil
		}
		return nil, err
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("icons: gx.lock: %w", err)
	}
	entries := map[string]Entry{}
	if section, ok := raw["icons"]; ok {
		if err := json.Unmarshal(section, &entries); err != nil {
			return nil, fmt.Errorf("icons: gx.lock icons: %w", err)
		}
	}
	return entries, nil
}

// saveLock merges one pin into gx.lock without touching other sections.
func saveLock(dir, set string, entry Entry) error {
	path := filepath.Join(dir, "gx.lock")
	raw := map[string]json.RawMessage{}
	if data, err := os.ReadFile(path); err == nil {
		if err := json.Unmarshal(data, &raw); err != nil {
			return fmt.Errorf("icons: gx.lock: %w", err)
		}
	}
	entries, err := readLock(dir)
	if err != nil {
		return err
	}
	entries[set] = entry
	section, err := json.Marshal(entries)
	if err != nil {
		return err
	}
	raw["icons"] = section
	data, err := json.MarshalIndent(raw, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return os.WriteFile(path, data, 0o644)
}
