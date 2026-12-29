# 升级与面板版本

CliRelay 分成两个部分，各有各的版本号。你要管的只有**服务**这一个，面板会自己更新。

<Flow name="versions" />

| 部分 | 仓库 | 怎么更新 |
| --- | --- | --- |
| **服务**（后端） | [kittors/CliRelay](https://github.com/kittors/CliRelay/releases) | 你来升级 |
| **管理面板**（前端） | [kittors/codeProxy](https://github.com/kittors/codeProxy/releases) | 自动更新到最新，每 3 小时检查一次 |

面板认得旧的服务：服务还没有的功能，面板不会显示。所以面板先变新是正常的，但想用上新功能，服务也要升级。

现在是什么版本，打开「系统信息」就知道：

<Shot name="system" alt="系统信息页面">

1. **版本**：服务的版本。
2. **UI 版本**：面板的版本。两个数字不一样是正常的。
3. **检查 Docker 更新**：看看有没有新的。

</Shot>

## 升级前

1. [备份](/deploy/docker#备份)数据库和配置。
2. 看一遍[发布说明](https://github.com/kittors/CliRelay/releases)，有要手动处理的会写在最前面。

## 升级

### 在面板里点

「系统信息」→「检查 Docker 更新」，有新的就会弹出来：

<Shot name="update" alt="发现新版本的弹窗">

1. **从哪个版本到哪个版本**。下面写着这一版改了什么。
2. **立即更新**：点它，会显示进行到哪一步。中间要重启，页面会自己连回来，不用管。

</Shot>

### 或者在服务器上敲命令

```bash
cd CliRelay
git pull
docker compose pull
docker compose up -d
```

数据库结构会在启动时自动升级。大库第一次启动可能要多等一会儿，看日志确认：

```bash
docker compose logs -f cli-proxy-api
```

## 退回旧版本

数据库升级后，旧版本不保证能读。要退回去，用升级前的备份恢复，再把镜像换成旧版本：

```bash
# .env 里加一行，版本号换成你要的
CLI_PROXY_IMAGE=ghcr.io/kittors/clirelay:v0.7.8
```

## 一直提示有新版本

服务升级了，但面板还是说有新版本，多半是面板没更新成功。按顺序看：

1. 看 `config.yaml` 里的 `remote-management.panel-github-repository`，应该是：

   ```yaml
   remote-management:
     panel-github-repository: "https://github.com/kittors/codeProxy"
   ```

   以前从别的项目迁过来的配置，这里可能还是旧地址，面板就一直从旧地址取。

2. 服务器能不能访问 GitHub。访问不了的话，设好 `proxy-url`。
3. 浏览器强制刷新一次。

## 只想用固定的面板

把 `remote-management.disable-control-panel` 设成 `true`，服务就不再下载和提供 `/manage`，由你自己用 nginx 之类的托管某个版本的 `panel-dist.zip`。

## 更新渠道

```yaml
auto-update:
  enabled: true
  channel: main   # 稳定版。想提前用新功能改成 dev
```

设成 `enabled: false` 就不再检查更新。
