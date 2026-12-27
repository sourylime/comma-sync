package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// releasePage stands in for GitHub: one release with one file, in the way the real one
// answers. change can spoil it.
func releasePage(t *testing.T, tag, name, content string, change func(files map[string]string, rel *ghRelease)) {
	t.Helper()
	sum := sha256.Sum256([]byte(content))
	hexSum := hex.EncodeToString(sum[:])
	files := map[string]string{name: content, "SHA256SUMS-Linux.txt": hexSum + "  " + name + "\n"}
	rel := &ghRelease{TagName: tag, HTMLURL: "https://example.com/release"}
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	at := srv.URL + "/" + defaultRepo + "/releases/download/" + tag + "/"
	rel.Assets = []ghAsset{{Name: name, URL: at + name, Size: int64(len(content)), Digest: "sha256:" + hexSum},
		{Name: "SHA256SUMS-Linux.txt", URL: at + "SHA256SUMS-Linux.txt"}}
	if change != nil {
		change(files, rel)
	}
	mux.HandleFunc("/repos/"+defaultRepo+"/releases", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode([]ghRelease{*rel, {TagName: "v0.9.0"}, {TagName: "v9.0.0", Draft: true}, {TagName: "v8.0.0", Prerelease: true}})
	})
	mux.HandleFunc("/"+defaultRepo+"/releases/download/", func(w http.ResponseWriter, r *http.Request) {
		f, ok := files[r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]]
		if !ok {
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, f)
	})
	api, page := releaseAPI, releaseFiles
	releaseAPI, releaseFiles = srv.URL, srv.URL
	t.Cleanup(func() { releaseAPI, releaseFiles = api, page })
	t.Setenv("COMMA_SYNC_CACHE_DIR", t.TempDir())
}

func TestFetchUpdate(t *testing.T) {
	deb := updateKind{"deb", ".deb", "SHA256SUMS-Linux.txt"}
	const name, content = "Comma.Sync_2.1.0_amd64.deb", "a package, supposedly"
	for _, c := range []struct {
		name, current string
		change        func(files map[string]string, rel *ghRelease)
		wrong         string
	}{
		{"good", "2.0.0", nil, ""},
		{"good without GitHub's own checksum", "2.0.0", func(_ map[string]string, r *ghRelease) { r.Assets[0].Digest = "" }, ""},
		{"already the newest", "2.1.0", nil, "no newer"},
		{"changed file", "2.0.0", func(f map[string]string, _ *ghRelease) { f[name] = "a package, SUPPOSEDLY" }, "isn't the one"},
		{"cut short", "2.0.0", func(f map[string]string, _ *ghRelease) { f[name] = "a pack" }, "early"},
		{"too long", "2.0.0", func(f map[string]string, _ *ghRelease) { f[name] += " and more" }, "bigger"},
		{"checksums disagree", "2.0.0", func(_ map[string]string, r *ghRelease) { r.Assets[0].Digest = "sha256:" + strings.Repeat("0", 64) }, "isn't the one"},
		{"no checksum", "2.0.0", func(f map[string]string, _ *ghRelease) { f["SHA256SUMS-Linux.txt"] = "" }, "no checksum"},
		{"nothing for this computer", "2.0.0", func(_ map[string]string, r *ghRelease) { r.Assets = r.Assets[1:] }, "no file"},
		{"from another page", "2.0.0", func(_ map[string]string, r *ghRelease) {
			r.Assets[0].URL = strings.Replace(r.Assets[0].URL, defaultRepo, "someone/else", 1)
		}, "own page"},
	} {
		t.Run(c.name, func(t *testing.T) {
			releasePage(t, "v2.1.0", name, content, c.change)
			path, _, ver, err := fetchUpdate(deb, c.current)
			if c.wrong != "" {
				if err == nil || !strings.Contains(err.Error(), c.wrong) {
					t.Fatalf("got %v, want an error about %q", err, c.wrong)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if b, _ := os.ReadFile(path); string(b) != content || ver != "2.1.0" {
				t.Errorf("got %q, version %s", b, ver)
			}
		})
	}
}

func TestDownloadStaysOnGitHub(t *testing.T) {
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "gotcha") }))
	defer elsewhere.Close()
	page := httptest.NewServer(http.RedirectHandler(elsewhere.URL, http.StatusFound))
	defer page.Close()
	old := releaseFiles
	releaseFiles = page.URL
	defer func() { releaseFiles = old }()
	r := &ghRelease{TagName: "v2.1.0"}
	a := &ghAsset{URL: page.URL + "/" + defaultRepo + "/releases/download/v2.1.0/x.deb"}
	var b strings.Builder
	if err := downloadAsset(r, a, &b, 100, nil); err == nil || b.Len() > 0 {
		t.Errorf("followed the download to another place: %v, %q", err, b.String())
	}
}

func TestNewestRelease(t *testing.T) {
	rels := []ghRelease{{TagName: "v1.9.0"}, {TagName: "v2.0.10"}, {TagName: "v2.0.9"}, {TagName: "v3.0.0", Draft: true}, {TagName: "gui-v2.5.0-beta.1", Prerelease: true}}
	if r, v := newestRelease(rels, "", false); r == nil || v != "2.0.10" {
		t.Errorf("got %v %s", r, v)
	}
	if r, v := newestRelease(rels, "gui-v", true); r == nil || v != "2.5.0" {
		t.Errorf("beta: got %v %s", r, v)
	}
}

func TestHelperIsNoInstallerToWindows(t *testing.T) {
	for _, w := range []string{"install", "setup", "update", "patch"} {
		if strings.Contains(helperName, w) {
			t.Errorf("%s: Windows asks for an administrator for a program with %q in its name", helperName, w)
		}
	}
}
