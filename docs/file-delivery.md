# Direct file creation

Upgrade the Gateway and permanent Agents together. Refresh the MCP client
and rediscover the operations, including the new revisions of
`process.execute` and `task.submit` (65,536 decoded UTF-8 bytes).
There is no data migration. An Agent missing the advertised capability is
rejected before dispatch. No shell fallback is used.

Both file operations are actions. Use `invoke` with the exact revision
from discovery. The examples show just the arguments. Use an existing
destination directory and an absolute path on the device. Existing files
are never overwritten. Each file is staged, hashed, synced and published
individually. Request cancellation stops outstanding work but cannot undo
a publication. After an uncertain result, check the destination with
`file.inspect` before retrying.

## file.write_batch

Use this for generated documents and small binary files. The Gateway
decodes all entries and computes their SHA-256 digests before sending a
single request to an Agent advertising `file.batch.v1`. No client-side
digest, external PUT or manual chunking is needed.

```json
{
  "device_id": "my-pc",
  "files": [
    {"path": "D:/docs/notes.md", "content": "# Notes\n"},
    {"path": "D:/docs/说明.md", "encoding": "utf8", "content": "# 说明\n"},
    {"path": "D:/docs/sample.bin", "encoding": "base64", "content": "AP8B"}
  ]
}
```

- Send 1 to 32 files totaling at most 1 MiB of **decoded** bytes. Client
  and reverse proxy request limits may be lower. Use standard padded
  Base64 without line breaks for binary data. Empty files are supported.
- Invalid encoding, oversized batches and duplicate literal paths fail
  before dispatch. The Agent checks paths on the target OS. A failure on
  one file does not roll back or prevent independent files.
- Inspect `written` and the ordered `files` array even on MCP errors.
  Each entry includes its path and either size and SHA-256 or an error.
  Correct and retry only failed entries.

## file.fetch

Use a URL when the device can download the bytes itself. The Agent must
advertise `file.fetch.v1`. The source and any redirect hosts see the
device's outbound IP. Do not send private application credentials.

```json
{
  "device_id": "my-pc",
  "url": "https://example.org/files/report.pdf",
  "path": "D:/docs/report.pdf"
}
```

- Public HTTPS on port 443 only. Every connection checks resolved addresses
  before dialing. No environment proxy, cookies, URL user info or Agent
  credentials. At most five HTTPS redirects are allowed.
- The Agent streams up to 256 MiB in 15 minutes. Supply optional `sha256`
  (64 hex characters) to require a matching digest before publication.
  Success returns `path`, `size` and `sha256`. The downloaded file is never run.
- This operation cannot read a client-private attachment without a
  device-accessible URL. For client-held binary streams see [File v2](file-v2.md).

## Verification

Run `go test ./...` and `go vet ./...`. On an upgraded test device use fresh
paths, verify mixed text and binary output bytes, retry the same paths to
check refusal, then fetch a known HTTPS fixture with a matching digest.
Check that a wrong digest leaves no file at a fresh destination.
