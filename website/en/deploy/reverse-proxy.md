# Reverse proxy and HTTPS

To let people open `https://your-domain`, put nginx in front of CliRelay. It takes care of the domain and the certificate.

<Flow name="proxy" />

The API, the panel and the portal are all on one port (8317 by default), so **pass the whole domain on**. There is no need to split it by path.

## nginx configuration

Replace the domain and the certificate paths, and save it as `/etc/nginx/conf.d/clirelay.conf`:

```nginx
map $http_upgrade $connection_upgrade {
    default upgrade;
    ''      close;
}

server {
    listen 80;
    server_name relay.example.com;
    return 301 https://$host$request_uri;
}

server {
    listen 443 ssl;
    server_name relay.example.com;

    ssl_certificate     /etc/letsencrypt/live/relay.example.com/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/relay.example.com/privkey.pem;

    # Requests with screenshots and long conversations are large; nginx stops at 1 MB
    client_max_body_size 128m;

    location / {
        proxy_pass http://127.0.0.1:8317;
        proxy_http_version 1.1;

        # WebSocket: Codex Responses and the live data of the panel
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection $connection_upgrade;

        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;

        # Send output as it is generated
        proxy_buffering off;

        # A thinking model may be silent for minutes
        proxy_read_timeout 3600s;
        proxy_send_timeout 3600s;
    }
}
```

Check it and apply it:

```bash
nginx -t && systemctl reload nginx
```

## Tell CliRelay the real client address

Without this, every client appears with the address of nginx: IP access control and login throttling would treat everybody as one person.

Add the address nginx connects from to `config.yaml`. With CliRelay in Docker and nginx on the host, that is the subnet of the Docker network:

```yaml
trusted-proxies:
  - "172.18.0.0/16"
```

To find it:

```bash
docker inspect cli-proxy-api -f '{{range .NetworkSettings.Networks}}{{.Gateway}}{{end}}'
```

If it prints `172.18.0.1`, use `172.18.0.0/16`. List only your own proxies. With `0.0.0.0/0` anybody could forge their address.

## Do not let people go around nginx

Docker publishes 8317 on every interface, past ufw. To listen on this machine only, put a `compose.override.yaml` next to `docker-compose.yml`:

```yaml
services:
  cli-proxy-api:
    ports: !override
      - "127.0.0.1:8317:8317"
      - "127.0.0.1:8085:8085"
      - "127.0.0.1:1455:1455"
      - "127.0.0.1:54545:54545"
      - "127.0.0.1:51121:51121"
      - "127.0.0.1:11451:11451"
```

`!override` needs Docker Compose 2.24.4 or later. Then run `docker compose up -d`.

## Admin panel for the private network only

To keep the panel inside your network, **do not block `/manage`**: the user portal and the key lookup page live under it too, and your users would be locked out. Block the calls the panel makes instead:

| Path | Used by | Can be blocked |
| --- | --- | --- |
| `/v1/`, `/v1beta/` and group paths | tools | No |
| `/manage/` | page files shared by the panel, the portal and key lookup | No |
| `/v0/portal/` | the user portal | No |
| `/v0/management/public/` | the portal and key lookup | No |
| `/v0/auth/` | signing in to the panel | **Yes** |
| the rest of `/v0/management/` | the panel | **Yes** |

Add this to the `server` above, before `location /`:

```nginx
    location ~ ^/v0/(auth|management)/(?!public/) {
        allow 10.0.0.0/8;       # your private network or VPN
        deny all;

        proxy_pass http://127.0.0.1:8317;
        proxy_http_version 1.1;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection $connection_upgrade;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_read_timeout 3600s;
    }
```

From outside, the sign-in page still appears, but nobody can sign in or read anything.

If a CDN sits in front, `$remote_addr` is the CDN's address. Restore the real one with nginx's `real_ip` module first, or `allow` means nothing.

## Check it

```bash
curl -fsS https://relay.example.com/healthz
curl -i https://relay.example.com/v1/models          # without a key: expect 401
```

Then send a long streaming request from a real tool and watch whether the text appears as it is generated. If it arrives in one piece, something is still buffering.
