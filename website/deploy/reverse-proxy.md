# 反向代理与 HTTPS

想让别人用 `https://你的域名` 打开，就在 CliRelay 前面放一个 nginx，由它管域名和证书。

<Flow name="proxy" />

接口、后台和门户都在同一个端口（默认 8317）上，所以**整个域名转给它就行**，不用按路径拆开。

## nginx 配置

把域名和证书路径换成你自己的，存成 `/etc/nginx/conf.d/clirelay.conf`：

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

    # 带截图和长对话的请求很大，nginx 默认只收 1 MB
    client_max_body_size 128m;

    location / {
        proxy_pass http://127.0.0.1:8317;
        proxy_http_version 1.1;

        # WebSocket：Codex 的 Responses 和面板的实时数据要用
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection $connection_upgrade;

        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;

        # 边生成边输出，不能攒着
        proxy_buffering off;

        # 模型想得久的时候，可能好几分钟没有新内容
        proxy_read_timeout 3600s;
        proxy_send_timeout 3600s;
    }
}
```

检查后生效：

```bash
nginx -t && systemctl reload nginx
```

## 让 CliRelay 知道真实 IP

不设的话，日志里所有人的 IP 都是 nginx 的，IP 访问控制和登录限流也会把所有人当成一个人。

在 `config.yaml` 里写上 nginx 连过来时用的地址。CliRelay 在 Docker 里、nginx 在宿主机上时，是 Docker 网络的网段：

```yaml
trusted-proxies:
  - "172.18.0.0/16"
```

查网段：

```bash
docker inspect cli-proxy-api -f '{{range .NetworkSettings.Networks}}{{.Gateway}}{{end}}'
```

显示 `172.18.0.1`，就填 `172.18.0.0/16`。只填你自己的代理，不要填 `0.0.0.0/0`，否则谁都能伪造 IP。

## 别让人绕过 nginx

Docker 默认把 8317 开在所有网卡上，而且会绕过 ufw。改成只监听本机，在 `docker-compose.yml` 旁边建 `compose.override.yaml`：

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

`!override` 需要 Docker Compose 2.24.4 以上。改完执行 `docker compose up -d`。

## 只让内网访问后台

想让后台只在公司网络里能用，**不要拦 `/manage`**：用户门户和 Key 查询页也在它下面，拦了使用者就进不去了。要拦的是后台用的接口：

| 路径 | 谁在用 | 能不能拦 |
| --- | --- | --- |
| `/v1/`、`/v1beta/` 和分组路径 | 工具 | 不能 |
| `/manage/` | 后台、门户、Key 查询共用的页面文件 | 不能 |
| `/v0/portal/` | 用户门户 | 不能 |
| `/v0/management/public/` | 门户、Key 查询 | 不能 |
| `/v0/auth/` | 后台登录 | **可以** |
| `/v0/management/` 的其余部分 | 后台 | **可以** |

在上面的 `server` 里，`location /` 之前加：

```nginx
    location ~ ^/v0/(auth|management)/(?!public/) {
        allow 10.0.0.0/8;       # 换成你的内网或 VPN 网段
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

从外面打开后台登录页还能看到页面，但登录不了，也读不到任何数据。

前面还有 CDN 的话，`$remote_addr` 是 CDN 的地址，要先用 nginx 的 `real_ip` 模块还原，`allow` 才有意义。

## 检查一遍

```bash
curl -fsS https://relay.example.com/healthz
curl -i https://relay.example.com/v1/models          # 没带 Key，应该是 401
```

再用真实的工具发一条长一点的流式请求，看是不是边生成边出现。一次全蹦出来，说明哪里还在缓冲。
