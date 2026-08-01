# GoDrop

GoDrop is a lightweight, self-hosted file-sharing service for moving files between devices on the same network. It is written in Go and uses a dependency-free browser interface.

## Features

- Drag-and-drop file uploads
- Cryptographically random 256-bit download links
- 1-hour, 24-hour, or 7-day expiration
- Optional one-time downloads
- Automatic cleanup of expired files
- Configurable upload size limit
- Upload progress, active-drop dashboard, and copyable links
- Local JSON metadata and filesystem storage
- Docker support and automated tests

## Run

```bash
go run .
```

Open `http://localhost:8080`. To use GoDrop from another device, open your computer's LAN address, for example `http://192.168.1.20:8080`.

> Your operating-system firewall may ask you to allow GoDrop on private networks.

## Docker

```bash
docker build -t godrop .
docker run -p 8080:8080 -v godrop-data:/data godrop
```

## Configuration

| Variable | Default | Description |
|---|---:|---|
| `PORT` | `8080` | Web server port |
| `DATA_DIR` | `data` | File and metadata directory |
| `MAX_UPLOAD_MB` | `100` | Maximum upload size in MB |

## Security notes

- Share links are random and difficult to guess, but anyone with a link can download its file.
- GoDrop is designed for trusted local networks. Put it behind HTTPS and authentication before exposing it publicly.
- Uploaded filenames are sanitized and stored under generated IDs.
- Security headers and strict request size limits are enabled.

## Test and build

```bash
go test ./...
go vet ./...
go build ./...
```

## Roadmap

- QR codes for faster phone transfers
- Optional PIN-protected links
- Folder uploads and ZIP streaming
- End-to-end encrypted transfers

## License

MIT
