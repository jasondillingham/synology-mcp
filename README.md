# synology-mcp

A Synology DSM **management** MCP server. Lets an agent (Claude Code) list, get,
and create shared folders, and read/set NFS exports.

Deliberately separate from `homelab-status-mcp`, which stays **read-only**: this
one does writes (create folder, set NFS rule), so the read/write split keeps the
blast radius of each clear.

## Why NFS goes over SSH
DSM's Web API silently no-ops on per-share NFS rules (verified on DSM 7 — the
`SYNO.Core.Share` call returns `success: true` but no export appears). So shares
are managed via the Web API, and NFS exports via SSH (`/etc/exports` + `exportfs`),
mirroring the flags DSM writes itself.

## Config (env)
```
SYNOLOGY_BASE_URL   https://<nas-ip>:5001
SYNOLOGY_USERNAME   <DSM admin user>
SYNOLOGY_PASSWORD   <DSM admin password>   # also used for ssh + sudo
SYNOLOGY_SSH_HOST   <user>@<nas-ip>         # required only for the NFS tools
```
NFS tools shell out to `sshpass`/`ssh` (install `sshpass`). DSM uses a self-signed
cert, so the API client skips TLS verification (LAN-only tool).

## Tools
| Tool | Kind | What |
|---|---|---|
| `list_shares` | read | name / volume / description of every share |
| `get_share` | read | one share's details |
| `create_shared_folder` | **write** | new shared folder (default `/volume1`) |
| `list_nfs_exports` | read | current `/etc/exports` |
| `set_nfs_export` | **write** | add an NFS rule (idempotent); `no_root_squash`/`read_write` loosen security, set deliberately |

## Build + smoke test
```sh
go build -o ~/go/bin/synology-mcp ./cmd/synology-mcp
synology-mcp -list        # list shares (proves API + auth)
synology-mcp -nfs-list    # cat /etc/exports (proves SSH path)
```

## Use from Claude Code
```jsonc
// .claude/settings.local.json → mcpServers
"synology": { "command": "/Users/you/go/bin/synology-mcp" }
```
(Set the `SYNOLOGY_*` env where the server runs.)

## Security note
This holds DSM admin credentials and can create shares + loosen NFS export
security. Intended for a trusted LAN/homelab operator context, not exposure.
