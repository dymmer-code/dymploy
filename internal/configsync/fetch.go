// Package configsync keeps a piece of the configuration of this server up to date from an external source (backlog
// dymploy #29): it asks the source, checks the whole answer against the catalogue of what the administrator allows, writes
// it as a drop-in file and has the daemon load it. Anything that is not right leaves the last good file in place.
package configsync

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/dymmer-code/dymploy/internal/config"
	"github.com/dymmer-code/dymploy/internal/secret"
)

// MaxAnswer is the largest answer accepted from a source.
const MaxAnswer = 4 << 20

const askTimeout = 30 * time.Second

// ErrSource is a failure of the source (it did not answer, or answered an error), as opposed to an answer that was not
// acceptable: the first is expected from time to time, the second needs a person to look.
var ErrSource = errors.New("the source did not answer")

// Fetch asks the source. client may be nil (a client that does not follow redirects and gives up after 30s is used).
func Fetch(ctx context.Context, src config.SourceConfig, client *http.Client) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, askTimeout)
	defer cancel()
	if src.URL != "" {
		return fetchURL(ctx, src, client)
	}
	return fetchCommand(ctx, src)
}

func fetchURL(ctx context.Context, src config.SourceConfig, client *http.Client) ([]byte, error) {
	token, err := secret.ReadFile(src.CredentialFile)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrSource, err)
	}
	if client == nil {
		client = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, src.URL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrSource, errors.Unwrap(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%w: it answered %d", ErrSource, resp.StatusCode)
	}
	return limitedRead(resp.Body)
}

func fetchCommand(ctx context.Context, src config.SourceConfig) ([]byte, error) {
	env := []string{"PATH=/usr/local/bin:/usr/bin:/bin", "HOME=" + os.TempDir(), "LANG=C.UTF-8"}
	if src.EnvFile != "" {
		extra, err := readEnv(src.EnvFile)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrSource, err)
		}
		env = append(env, extra...)
	}
	cmd := exec.CommandContext(ctx, src.Command[0], src.Command[1:]...)
	cmd.Env = env
	var out cappedBuffer
	out.max = MaxAnswer + 1
	cmd.Stdout = &out // what it prints on its error output is never kept: it may hold what the command was given
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("%w: the command did not finish within %s", ErrSource, askTimeout)
		}
		return nil, fmt.Errorf("%w: the command failed: %v", ErrSource, err)
	}
	if out.buf.Len() > MaxAnswer {
		return nil, fmt.Errorf("the answer is larger than %d MiB", MaxAnswer>>20)
	}
	return out.buf.Bytes(), nil
}

func limitedRead(r io.Reader) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(r, MaxAnswer+1))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrSource, err)
	}
	if len(raw) > MaxAnswer {
		return nil, fmt.Errorf("the answer is larger than %d MiB", MaxAnswer>>20)
	}
	return raw, nil
}

// readEnv parses NAME=value lines (blank lines and # comments are ignored). The values are never shown.
func readEnv(path string) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("env_file: %w", err)
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || st.Mode().Perm()&0o007 != 0 {
		return nil, fmt.Errorf("env_file %s must not be readable by others", path)
	}
	var out []string
	sc := bufio.NewScanner(f)
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name, _, ok := strings.Cut(line, "=")
		if !ok || name == "" || strings.ContainsAny(name, " \t") {
			return nil, fmt.Errorf("env_file %s line %d is not NAME=value", path, n)
		}
		out = append(out, line)
	}
	return out, sc.Err()
}

// cappedBuffer keeps at most max bytes and discards the rest, so a runaway command cannot use memory.
type cappedBuffer struct {
	buf bytes.Buffer
	max int
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	if room := c.max - c.buf.Len(); room > 0 {
		if len(p) > room {
			c.buf.Write(p[:room])
		} else {
			c.buf.Write(p)
		}
	}
	return len(p), nil
}
