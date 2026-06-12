// Package synology is a management client for Synology DSM: shared folders via
// the DSM Web API (SYNO.Core.Share), NFS exports via SSH (the DSM API silently
// no-ops on per-share NFS rules, verified on DSM 7, so /etc/exports + exportfs
// over SSH is the reliable path).
//
// Config (env):
//
//	SYNOLOGY_BASE_URL   e.g. https://<nas-ip>:5001
//	SYNOLOGY_USERNAME   DSM admin user
//	SYNOLOGY_PASSWORD   DSM admin password (also used for ssh + sudo)
//	SYNOLOGY_SSH_HOST   e.g. user@<nas-ip>  (required only for NFS tools; needs sshpass)
package synology

import (
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"time"
)

type Client struct {
	base, user, pass, sshHost string
	hc                        *http.Client
}

func New(base, user, pass, sshHost string) *Client {
	return &Client{
		base: strings.TrimRight(base, "/"), user: user, pass: pass, sshHost: sshHost,
		hc: &http.Client{Timeout: 25 * time.Second, Transport: &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}, // DSM uses a self-signed cert
	}
}

func FromEnv() (*Client, error) {
	base, user, pass := os.Getenv("SYNOLOGY_BASE_URL"), os.Getenv("SYNOLOGY_USERNAME"), os.Getenv("SYNOLOGY_PASSWORD")
	if base == "" || user == "" || pass == "" {
		return nil, fmt.Errorf("set SYNOLOGY_BASE_URL, SYNOLOGY_USERNAME, SYNOLOGY_PASSWORD")
	}
	return New(base, user, pass, os.Getenv("SYNOLOGY_SSH_HOST")), nil
}

func (c *Client) call(api, version, method string, params url.Values, sid string) (json.RawMessage, error) {
	if params == nil {
		params = url.Values{}
	}
	params.Set("api", api)
	params.Set("version", version)
	params.Set("method", method)
	if sid != "" {
		params.Set("_sid", sid)
	}
	resp, err := c.hc.PostForm(c.base+"/webapi/entry.cgi", params)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var r struct {
		Success bool            `json:"success"`
		Data    json.RawMessage `json:"data"`
		Error   *struct {
			Code int `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, err
	}
	if !r.Success {
		code := 0
		if r.Error != nil {
			code = r.Error.Code
		}
		return nil, fmt.Errorf("DSM %s.%s failed (code %d): %s", api, method, code, string(body))
	}
	return r.Data, nil
}

func (c *Client) login() (string, error) {
	v := url.Values{}
	v.Set("account", c.user)
	v.Set("passwd", c.pass)
	v.Set("format", "sid")
	v.Set("session", "Core")
	data, err := c.call("SYNO.API.Auth", "7", "login", v, "")
	if err != nil {
		return "", err
	}
	var d struct {
		SID string `json:"sid"`
	}
	json.Unmarshal(data, &d)
	if d.SID == "" {
		return "", fmt.Errorf("login returned no sid")
	}
	return d.SID, nil
}

func (c *Client) logout(sid string) {
	v := url.Values{}
	v.Set("session", "Core")
	c.call("SYNO.API.Auth", "7", "logout", v, sid)
}

// session logs in, runs fn with the sid, logs out, and retries once if DSM
// reports a transient invalid session (code 119), which it occasionally does
// on a freshly-minted sid.
func (c *Client) session(fn func(sid string) (json.RawMessage, error)) (json.RawMessage, error) {
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		sid, err := c.login()
		if err != nil {
			lastErr = err
			continue
		}
		data, err := fn(sid)
		c.logout(sid)
		if err != nil && attempt == 0 && strings.Contains(err.Error(), "code 119") {
			lastErr = err
			continue
		}
		return data, err
	}
	return nil, lastErr
}

type Share struct {
	Name    string `json:"name"`
	VolPath string `json:"vol_path"`
	Desc    string `json:"desc"`
}

func (c *Client) ListShares() ([]Share, error) {
	data, err := c.session(func(sid string) (json.RawMessage, error) {
		return c.call("SYNO.Core.Share", "1", "list", nil, sid)
	})
	if err != nil {
		return nil, err
	}
	var d struct {
		Shares []Share `json:"shares"`
	}
	json.Unmarshal(data, &d)
	return d.Shares, nil
}

func (c *Client) GetShare(name string) (string, error) {
	data, err := c.session(func(sid string) (json.RawMessage, error) {
		v := url.Values{}
		v.Set("name", name)
		v.Set("additional", `["hidden","encryption","is_aclmode","vol_path"]`)
		return c.call("SYNO.Core.Share", "1", "get", v, sid)
	})
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// CreateShare creates a shared folder (default /volume1). Verified on DSM 7.
func (c *Client) CreateShare(name, volPath, desc string) error {
	if volPath == "" {
		volPath = "/volume1"
	}
	_, err := c.session(func(sid string) (json.RawMessage, error) {
		info := map[string]any{"name": name, "vol_path": volPath, "desc": desc,
			"enable_share_compress": false, "enable_share_cow": false, "enable_recycle_bin": false, "hidden": false}
		b, _ := json.Marshal(info)
		v := url.Values{}
		v.Set("name", name)
		v.Set("shareinfo", string(b))
		return c.call("SYNO.Core.Share", "1", "create", v, sid)
	})
	return err
}

// --- NFS via SSH (the DSM Web API silently ignores per-share NFS rules) ---

func shQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func (c *Client) sshSudo(remoteScript string) (string, error) {
	if c.sshHost == "" {
		return "", fmt.Errorf("set SYNOLOGY_SSH_HOST (e.g. user@<nas-ip>) for NFS operations")
	}
	full := "echo " + shQuote(c.pass) + " | sudo -S sh -c " + shQuote(remoteScript)
	cmd := exec.Command("sshpass", "-p", c.pass, "ssh", "-o", "StrictHostKeyChecking=no", c.sshHost, full)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("ssh: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

func (c *Client) ListNFSExports() (string, error) {
	return c.sshSudo("cat /etc/exports")
}

// SetNFSExport adds (idempotently) an NFS rule for a share, mirroring the flags
// Synology itself writes. Ensures a trailing newline first (a missing one
// corrupts /etc/exports), then exportfs -ra to apply.
func (c *Client) SetNFSExport(share, clientCIDR string, readWrite, noRootSquash bool) (string, error) {
	if share == "" || clientCIDR == "" {
		return "", fmt.Errorf("share and client_cidr are required")
	}
	rw := "ro"
	if readWrite {
		rw = "rw"
	}
	squash := "root_squash"
	if noRootSquash {
		squash = "no_root_squash"
	}
	path := "/volume1/" + share
	line := fmt.Sprintf("%s %s(%s,async,no_wdelay,crossmnt,insecure,%s,insecure_locks,sec=sys,anonuid=1025,anongid=100)",
		path, clientCIDR, rw, squash)
	script := fmt.Sprintf(
		`grep -q "%s %s" /etc/exports || { [ -n "$(tail -c1 /etc/exports)" ] && echo >> /etc/exports; echo %s >> /etc/exports; }; exportfs -ra; grep "%s" /etc/exports`,
		path, clientCIDR, shQuote(line), path)
	return c.sshSudo(script)
}

// DeleteShare removes a shared folder. Destructive — exposed only via the CLI,
// never as an MCP tool, so an agent can't drop a share.
func (c *Client) DeleteShare(name string) error {
	_, err := c.session(func(sid string) (json.RawMessage, error) {
		v := url.Values{}
		v.Set("name", fmt.Sprintf("[%q]", name))
		return c.call("SYNO.Core.Share", "1", "delete", v, sid)
	})
	return err
}

// RemoveNFSExport drops a share's line from /etc/exports and re-exports.
func (c *Client) RemoveNFSExport(share string) (string, error) {
	path := "/volume1/" + share
	script := fmt.Sprintf(
		`grep -v "^%s " /etc/exports > /tmp/exp.tmp && cat /tmp/exp.tmp > /etc/exports && rm -f /tmp/exp.tmp; exportfs -ra; echo "removed %s"`,
		path, path)
	return c.sshSudo(script)
}
