# Simple Cloudflare DDNS

A minimal Cloudflare Dynamic DNS client written in Go. No dependencies, single binary, configured entirely via environment variables.

**How it works**: Detect public IP → Compare with Cloudflare DNS record → Update only when changed

- Updates one or multiple Cloudflare DNS records in a single process
- IPv4 (`A`) and IPv6 (`AAAA`) support
- Auto-selects IP detection service based on record type (IPv4 or IPv6 endpoints of icanhazip / ifconfig.co / ipify)
- Multi-arch: `linux/amd64`, `linux/arm64`
- Runs as non-root user, Alpine-based (~20MB)

## Quick Start

### Docker run

```bash
docker run -d \
  --name cloudflare-ddns \
  --restart unless-stopped \
  -e CF_API_TOKEN=your-token \
  -e 'CF_RECORDS=[{"zone_id":"zone-id-1","record_name":"home.example.com","record_type":"A"},{"zone_id":"zone-id-2","record_name":"nas.example.net","record_type":"AAAA"}]' \
  betterlmy/simple-cloudflare-ddns:latest
```

### Docker Compose

```yaml
services:
  cloudflare-ddns:
    image: betterlmy/simple-cloudflare-ddns:latest
    restart: unless-stopped
    environment:
      CF_API_TOKEN: your-token
      CF_RECORDS: >-
        [
          {"zone_id":"zone-id-1","record_name":"home.example.com","record_type":"A"},
          {"zone_id":"zone-id-2","record_name":"nas.example.net","record_type":"AAAA"}
        ]
      # CF_CHECK_INTERVAL: 300
```

## Environment Variables

| Variable            | Required | Description                                                                                                 |
| ------------------- | -------- | ----------------------------------------------------------------------------------------------------------- |
| `CF_API_TOKEN`      | Yes      | Cloudflare API token (DNS edit permission)                                                                  |
| `CF_RECORDS`        | Yes      | JSON array of DNS records; use a one-element array for one domain                                          |
| `CF_CHECK_INTERVAL` | No       | Check interval in seconds (default: `300`)                                                                  |
| `CF_TTL`            | No       | Default DNS TTL in seconds for records that omit `ttl` (default: inherits existing record)                  |
| `CF_PROXIED`        | No       | Default `true` or `false` for records that omit `proxied` (default: inherits existing record)               |
| `CF_IP_URLS`        | No       | Comma-separated IP detection service URLs (default: built-in list, auto-selected based on record type)      |

## How to Get Cloudflare Credentials

**API Token**
1. Go to [Cloudflare API Tokens](https://dash.cloudflare.com/profile/api-tokens)
2. Create Token → "Edit zone DNS" template
3. Set permissions: `Zone:DNS:Edit`, select your zone

**Zone ID**
1. Go to [Cloudflare Dashboard](https://dash.cloudflare.com/)
2. Select your domain → find "Zone ID" in the bottom-right of the Overview page

## Notes

- If your environment uses a proxy, add `*.ipify.org`, `ifconfig.co`, `*.icanhazip.com` to the bypass list.
- For cron usage, run the binary with `-once` flag (not applicable in Docker daemon mode).

## Source

[github.com/betterlmy/simple-cloudflare-ddns](https://github.com/betterlmy/simple-cloudflare-ddns)
