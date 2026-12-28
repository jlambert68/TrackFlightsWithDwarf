package dwarf

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type Media struct {
	Path     string `json:"filePath"`
	Size     int64  `json:"fileSize"`
	Camera   int    `json:"camId"`
	Modified int64  `json:"modificationTime"`
	Duration int64  `json:"videoDuration"`
}
type Album struct {
	Files  []Media
	Offset time.Duration
}

var videoPath = regexp.MustCompile(`^/DWARF3/Videos/DWARF3_TELE_[a-zA-Z0-9_.-]+[.](mp4|mov)$`)

func (c *Client) Album(ctx context.Context) (Album, error) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "POST", c.httpURL+"/album/list/mediaInfos", strings.NewReader(`{"mediaType":0,"pageIndex":1,"pageSize":100}`))
	if err != nil {
		return Album{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	r, err := c.http.Do(req)
	if err != nil {
		return Album{}, err
	}
	defer r.Body.Close()
	var reply struct {
		Code *int
		Data []Media
	}
	if r.StatusCode != 200 || json.NewDecoder(io.LimitReader(r.Body, 2<<20)).Decode(&reply) != nil || reply.Code == nil || *reply.Code != 0 {
		return Album{}, errors.New("invalid DWARF album response")
	}
	var a Album
	if now, err := http.ParseTime(r.Header.Get("Date")); err == nil {
		a.Offset = time.Until(now).Round(time.Second)
	}
	for _, m := range reply.Data {
		if m.Camera == 0 && videoPath.MatchString(m.Path) {
			a.Files = append(a.Files, m)
		}
	}
	return a, nil
}
func (a Album) NewFiles(before Album, start, end time.Time) []Media {
	seen := map[string]bool{}
	for _, m := range before.Files {
		seen[m.Path] = true
	}
	var result []Media
	for _, m := range a.Files {
		if !seen[m.Path] && m.Modified >= start.Add(before.Offset-2*time.Second).Unix() && m.Modified <= end.Add(before.Offset+2*time.Second).Unix() {
			result = append(result, m)
			seen[m.Path] = true
		}
	}
	return result
}
func (c *Client) Download(ctx context.Context, m Media, dest string) error {
	if !videoPath.MatchString(m.Path) || m.Size <= 0 {
		return errors.New("invalid telephoto media")
	}
	u, err := url.Parse(c.httpURL)
	if err != nil {
		return err
	}
	ftp := url.URL{Scheme: "ftp", Host: u.Hostname(), Path: "/Videos/" + path.Base(m.Path)}
	// The camera exposes /DWARF3 as the anonymous FTP root. Ignore curlrc and proxies.
	temp := dest + ".part"
	cmd := exec.CommandContext(ctx, "curl", "-q", "--noproxy", "*", "--fail", "--silent", "--show-error", "--connect-timeout", "5", "--speed-limit", "1024", "--speed-time", "30", "--max-filesize", strconv.FormatInt(m.Size, 10), "--output", temp, ftp.String())
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("download: %w %s", err, out)
	}
	if err = VerifyFile(ctx, temp, m.Size); err != nil {
		return err
	}
	return os.Rename(temp, dest)
}
func VerifyFile(ctx context.Context, name string, size int64) error {
	st, err := os.Lstat(name)
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() || st.Size() != size || size <= 0 {
		return errors.New("incomplete DWARF video")
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-protocol_whitelist", "file", "-select_streams", "v:0", "-show_entries", "stream=width,height:format=duration", "-of", "json", name).Output()
	if err != nil {
		return fmt.Errorf("probe DWARF video: %w", err)
	}
	var v struct {
		Streams []struct{ Width, Height int }
		Format  struct{ Duration string }
	}
	if err = json.Unmarshal(out, &v); err != nil {
		return err
	}
	duration, _ := strconv.ParseFloat(v.Format.Duration, 64)
	if len(v.Streams) == 0 || v.Streams[0].Width <= 0 || v.Streams[0].Height <= 0 || !(duration > 0) {
		return errors.New("missing playable video stream or duration")
	}
	return nil
}
