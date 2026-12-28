// Package update replaces the dymploy binary with the one of a published release.
//
// It reads the releases as a repository serves them: <url>/latest redirects to <url>/tag/<version>,
// and <url>/download/<version>/ has one archive per system and the SHA-256 of each in checksums.txt.
// It only changes the file: restarting what runs it is the administrator's business.
package update

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// DefaultURL is where the releases of dymploy are published.
const DefaultURL = "https://github.com/dymmer-code/dymploy/releases"

// maxSize bounds what is downloaded and unpacked.
const maxSize = 200 << 20

var versionRE = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$`)

// Updater updates one installed binary.
type Updater struct {
	URL        string // releases page; empty means DefaultURL
	OS, Arch   string
	Executable string // the binary to replace; a link is followed
	Client     *http.Client
}

func (u Updater) url(parts ...string) string {
	base := u.URL
	if base == "" {
		base = DefaultURL
	}
	return strings.TrimRight(base, "/") + "/" + strings.Join(parts, "/")
}

func (u Updater) client() *http.Client {
	if u.Client != nil {
		return u.Client
	}
	return &http.Client{Timeout: 5 * time.Minute}
}

// Latest is the version of the latest release.
func (u Updater) Latest(ctx context.Context) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, u.url("latest"), nil)
	if err != nil {
		return "", err
	}
	res, err := u.client().Do(req)
	if err != nil {
		return "", fmt.Errorf("asking for the latest release: %w", err)
	}
	res.Body.Close()
	// The client followed the redirection: the address it ended at names the release.
	at := res.Request.URL.Path
	v := path.Base(at)
	if path.Base(path.Dir(at)) != "tag" || !versionRE.MatchString(v) {
		return "", fmt.Errorf("there is no latest release at %s", u.url("latest"))
	}
	return v, nil
}

func (u Updater) get(ctx context.Context, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	res, err := u.client().Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s answered %s", url, res.Status)
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, maxSize+1))
	if err == nil && len(data) > maxSize {
		err = fmt.Errorf("%s is too big", url)
	}
	return data, err
}

// Install puts the given release in place of the executable, keeping the previous one beside it as
// <executable>.previous. Nothing changes unless the download matches its checksum and the new binary
// runs and says it is that version.
func (u Updater) Install(ctx context.Context, version string) error {
	if !versionRE.MatchString(version) {
		return fmt.Errorf("%q is not a version (vX.Y.Z)", version)
	}
	exe, err := filepath.EvalSymlinks(u.Executable)
	if err != nil {
		return err
	}
	name := fmt.Sprintf("dymploy_%s_%s_%s", version, u.OS, u.Arch)
	sums, err := u.get(ctx, u.url("download", version, "checksums.txt"))
	if err != nil {
		return err
	}
	want := ""
	for _, line := range strings.Split(string(sums), "\n") {
		if f := strings.Fields(line); len(f) == 2 && f[1] == name+".tar.gz" {
			want = f[0]
		}
	}
	if want == "" {
		return fmt.Errorf("release %s has no %s.tar.gz", version, name)
	}
	archive, err := u.get(ctx, u.url("download", version, name+".tar.gz"))
	if err != nil {
		return err
	}
	if got := sha256.Sum256(archive); hex.EncodeToString(got[:]) != want {
		return errors.New("the SHA-256 of the download is not the one in checksums.txt")
	}
	binary, err := extract(archive, name+"/dymploy")
	if err != nil {
		return err
	}

	// Beside the executable, so that the final rename stays in one file system.
	tmp, err := os.CreateTemp(filepath.Dir(exe), ".dymploy-*")
	if err != nil {
		return fmt.Errorf("cannot write beside %s (run it as a user that can): %w", exe, err)
	}
	defer os.Remove(tmp.Name()) // gone already once renamed
	_, err = tmp.Write(binary)
	if err = errors.Join(err, tmp.Chmod(0o755), tmp.Close()); err != nil {
		return err
	}
	out, err := exec.CommandContext(ctx, tmp.Name(), "version").Output()
	if err != nil {
		return fmt.Errorf("the new binary does not run: %w", err)
	}
	if f := strings.Fields(string(out)); len(f) == 0 || f[len(f)-1] != version {
		return fmt.Errorf("the new binary says it is %q, not %s", strings.TrimSpace(string(out)), version)
	}
	old, err := os.ReadFile(exe)
	if err != nil {
		return err
	}
	if err := os.WriteFile(exe+".previous", old, 0o755); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), exe)
}

func extract(archive []byte, want string) ([]byte, error) {
	gz, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return nil, err
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("the archive has no %s", want)
		}
		if err != nil {
			return nil, err
		}
		if h.Name == want && h.Typeflag == tar.TypeReg {
			return io.ReadAll(io.LimitReader(tr, maxSize))
		}
	}
}
