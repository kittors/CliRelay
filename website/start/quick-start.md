# 快速开始

装好、接一个上游、建一个用户、发出第一条请求，大约十分钟。需要一台装了 Docker 和 Docker Compose 的机器。

## 1. 装起来

```bash
git clone https://github.com/kittors/CliRelay.git
cd CliRelay
docker compose up -d
```

这会启动 CliRelay、PostgreSQL 15、Redis 7 和更新器。第一次启动时，`clirelay-init` 会生成 `.env` 和 `config.yaml`，里面的密码和密钥都是随机的。

::: tip Linux 上写不进去？
容器用 `10001:10001` 这个用户运行。挂载目录的属主不对时，先执行：

```bash
sudo chown -R 10001:10001 auths logs data
```
:::

看一眼管理员密码：

```bash
grep CLIRELAY_ADMIN_PASSWORD .env
```

然后打开 `http://你的主机:8317/manage`，用户名 `admin`，密码就是上面那个。

## 2. 接一个上游

上游就是真正提供模型的那一方。两种接法，选一种：

- **用订阅登录**（Claude、Codex、Gemini 等）：「AI 账号」→「添加 AI 账号」，按页面上的步骤走。
- **用 API Key**：「AI 供应商」里选类型，填 Key 和地址。

接好后，「模型广场」里会列出现在能用的模型。更多接法见[接入上游](/admin/upstreams)。

## 3. 建一个用户

「门户用户」→「新建门户用户」，填个昵称就能保存，用户名和密码留空会自动生成。

保存后会弹出门户地址、用户名、密码和一把 API Key。**密码和 Key 只显示这一次**，点「复制邀请信息」把整段发给对方；自己用的话，把 Key 记下来。

全新安装没有任何 Key，建之前所有请求都会被拒绝，这是正常的。

## 4. 发出第一条请求

把下面的 Key 和模型名换成你自己的，模型名以「模型广场」里列出的为准：

```bash
curl http://localhost:8317/v1/chat/completions \
  -H "Authorization: Bearer sk-你的Key" \
  -H "Content-Type: application/json" \
  -d '{"model": "gpt-5.6-sol", "messages": [{"role": "user", "content": "你好"}]}'
```

有回复就成了。打开「请求日志」，能看到刚才这一条走了哪个渠道、用了多少 token、花了多少钱。

## 接下来

- 把 Claude Code、Codex 接上：[接入工具](/use/tools)
- 弄清几种账号的区别：[谁用什么登录](/start/people)
- 给同事开后台：[后台成员与角色](/admin/roles)
- 对外提供服务之前：[生产检查清单](/deploy/production-checklist)
