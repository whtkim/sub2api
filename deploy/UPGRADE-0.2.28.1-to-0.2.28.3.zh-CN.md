# Sub2API 生产升级手册 · 0.2.28.1 → 0.2.28.3

**可以直接升级，跳过 0.2.28.2。** 本次只更换应用镜像，沿用原 PostgreSQL、Redis、应用数据目录和密钥。安排一次停写维护窗口。首个新版进程启动时会自动修改数据库，**即使健康检查失败，迁移也可能已经提交**。回退按第 7 节判断。

| 阶段 | 执行内容 | 继续条件 |
| --- | --- | --- |
| 窗口前 | [核对部署](#inventory) → [确认密钥](#key) → [准备镜像和演练](#stage) | 能找到原密钥或已确认没有旧密文，备份能恢复，旧镜像可用 |
| 维护中 | [停写和备份](#backup) → [启动一个新版实例](#upgrade) | 数据库、应用文件、密钥和 Redis 恢复点齐全 |
| 放量前后 | [核对数据和功能](#verify) → 逐步放量 | 迁移、旧用户登录、业务请求、扣费和持久化均通过 |
| 异常 | [回滚](#rollback) → [排障](#issues) | 恢复到同一个时间点，确认无未处理的生产写入 |

**选择执行路径。** 主流程适用于 **Docker Compose v2，PostgreSQL 或 Redis 外置**。以 Linux、Bash、一个应用容器为例，外部既包括托管服务，也包括其他主机或其他 Compose 项目里的服务。两项都外置时使用第 1.2、1.3 节。仅一项外置时，另一项用[附录 A](#platforms)替换。多机部署先排空并停掉所有应用副本，只在一台上做首次启动。

**禁止操作。** 不运行新装脚本，不覆盖现有 `.env`，不执行 `down -v`、卷清理、全项目拉取或重建，不调整 PostgreSQL 大版本、Redis 持久化策略和原有 JWT 密钥。不要把完整 `docker inspect`、渲染后的 Compose、密钥、连接串或未脱敏日志贴到工单。

<a id="inventory"></a>
## 1. 窗口前核对实例和存储

### 1.1 原 Compose 项目

在实际生产主机上使用有权限的运维账号。以下命令分段执行，每段核对结果后再继续。使用同一个专用 Bash 会话，任何命令报错都先停下。重新登录时按变更记录恢复变量，尤其是原备份路径，不能拿新建空目录代替。

```bash
set -euo pipefail
set +x
umask 077
docker context show
docker compose version
jq --version
docker compose ls
docker ps --format 'table {{.Names}}\t{{.Image}}\t{{.Ports}}'
```

从运行中的**应用**容器获取项目名、服务名、部署目录、原配置文件列表及挂载。实际使用多份 `-f`、`--env-file`、`--profile` 或外部注入时，按原启动顺序完整保留。

```bash
APP_CONTAINER=sub2api    # 按上一步的应用容器名修改
PROJECT=$(docker inspect -f '{{index .Config.Labels "com.docker.compose.project"}}' "$APP_CONTAINER")
APP=$(docker inspect -f '{{index .Config.Labels "com.docker.compose.service"}}' "$APP_CONTAINER")
docker inspect -f 'dir={{index .Config.Labels "com.docker.compose.project.working_dir"}} files={{index .Config.Labels "com.docker.compose.project.config_files"}}' "$APP_CONTAINER"
docker inspect -f '{{range .Mounts}}{{println .Type .Source "->" .Destination "rw=" .RW}}{{end}}' "$APP_CONTAINER"
printf 'project=%s app=%s\n' "$PROJECT" "$APP"
```

| 部署方式 | 应用数据 | PostgreSQL、Redis |
| --- | --- | --- |
| `docker-compose.yml` | `sub2api_data` 命名卷挂载到 `/app/data` | `postgres_data`、`redis_data` 命名卷，实际名称通常带项目名前缀 |
| `docker-compose.local.yml` | `./data:/app/data` | `./postgres_data`、`./redis_data`，必须沿用原绝对路径 |
| `docker-compose.standalone.yml` | 默认是 `sub2api_data` | 外部服务，按主流程执行 |
| 自定义 | 以实际挂载、`DATA_DIR` 和密钥注入方式为准 | 按原部署清单调整 |

标签为空、原挂载丢失、容器用了临时文件系统、无法确认项目名或数据库时，先查清部署来源。不要在另一个目录启动同名项目。下文按单文件和 `.env` 示范，替换示例路径。若为多份配置，扩展 `FILES` 数组，最后一个覆盖文件优先级最高。

```bash
cd /opt/sub2api                         # 改为上面确认的原目录
FILES=(docker-compose.standalone.yml)   # 使用实际的一个或多个文件名
ENV_FILE=.env
BASE=(-p "$PROJECT" --env-file "$ENV_FILE")
for file in "${FILES[@]}"; do BASE+=(-f "$file"); done
s2compose() { docker compose "${BASE[@]}" "$@"; }
s2image() { s2compose config --format json | jq -er --arg app "$APP" '.services[$app].image'; }
s2compose config -q
s2compose config --services
s2compose ps
OLD_CID=$(docker inspect -f '{{.Id}}' "$APP_CONTAINER")
test "$(s2compose ps -q "$APP")" = "$OLD_CID"
OLD_ID=$(docker inspect -f '{{.Image}}' "$OLD_CID")
docker inspect -f 'ref={{.Config.Image}} id={{.Image}}' "$OLD_CID"
docker image inspect -f '{{.Os}}/{{.Architecture}} {{json .RepoDigests}}' "$OLD_ID"
s2compose exec -T "$APP" /app/sub2api -version
```

仓库模板默认使用 `weishaw/sub2api:latest`，本次发布使用 **`whtkim/sub2api`**。不要直接套用模板中的镜像名。发布记录如下，摘要是多架构索引，容器镜像 ID 与索引或单架构清单摘要可能不同。

| Docker Hub 标签 | 二进制版本与提交 | 发布索引摘要 |
| --- | --- | --- |
| `whtkim/sub2api:0.2.28.1` | `0.2.28`，`ae0cc3f01` | `sha256:45945715e1eb6fc721ea4670ec4ed97a9a4fa5d0cc5e946ea3c3a41589fa2238` |
| `whtkim/sub2api:0.2.28.3` | `0.2.28.3`，`9922143beaf172c305fa5a38d859afd457bb5f2f` | `sha256:fb4100d71f773d86d5be1b3b6c73655513765e9d5b46c1265070ab451724a836` |

旧版程序只打印 `0.2.28` 是该镜像的实际表现。若旧提交或来源不同，先用真实旧镜像和数据库副本演练。不要凭版本字符串推断迁移基础。

检查主机、备份盘、数据库和 Docker 数据目录的可用空间、inode 和读写状态。预留新旧镜像、备份、还原副本、迁移 WAL 和正常增长所需空间。空间按演练峰值估算，出现 `read-only file system`、`no space left on device` 或数据库处于恢复状态就暂停。

```bash
df -h .
df -i .
docker info --format 'Docker root={{.DockerRootDir}}'
docker system df
s2compose exec -T "$APP" sh -ec '
  printf "PG host=%s port=%s db=%s user=%s tls=%s\n" \
    "${DATABASE_HOST:-}" "${DATABASE_PORT:-}" "${DATABASE_DBNAME:-}" "${DATABASE_USER:-}" "${DATABASE_SSLMODE:-}"
  printf "Redis host=%s port=%s db=%s tls=%s\n" \
    "${REDIS_HOST:-}" "${REDIS_PORT:-}" "${REDIS_DB:-}" "${REDIS_ENABLE_TLS:-}"
'
```

核对实际连接的主机、端口、库名和 TLS。空值请从原配置文件和密钥管理系统确认。`host.docker.internal` 或容器服务名只在相应网络内有效，运维机使用指向**同一实例**的可达地址。外部 PG 与 Redis 的磁盘、备份配额和告警需到各自实例或云控制台确认。

### 1.2 外部 PostgreSQL

在能访问主库的受控运维机准备 `psql`、`pg_dump`、`pg_restore`，推荐与服务端同主版本。下面假设生产主机同时可作为运维机。若为不同主机，在数据库运维机执行 `s2sql`、`s2dump`、`s2toc` 和还原命令，使用相同变更编号，并将备份和基线通过受控通道汇总后校验。应用连接池使用事务池化时，迁移需要稳定的会话级锁，先与 DBA 核对直连主库或会话池路径。

配置本机 libpq 服务条目 `~/.pg_service.conf`，只写连接参数。例子里的域名、数据库、用户和 CA 路径要改成实际值。保留原 TLS 策略。密码通过权限 `0600` 的 `~/.pgpass` 或现有密钥系统提供。不要把密码拼进 URL。迁移时应用角色要能创建表、索引，修改 `usage_logs` 并更新相关表，备份角色需要完整读取权限。

```ini
[sub2api_live]
host=pg-writer.example.invalid
port=5432
dbname=sub2api
user=sub2api
sslmode=verify-full
sslrootcert=/etc/sub2api/pg-ca.pem
connect_timeout=8
```

```bash
PG_LIVE='service=sub2api_live'
s2sql() { psql -X -w -v ON_ERROR_STOP=1 -d "$PG_LIVE" "$@"; }
s2dump() { pg_dump -w -Fc -d "$PG_LIVE"; }
s2toc() { pg_restore --list; }
pg_dump --version
s2sql -Atc 'SHOW server_version'
```

### 1.3 外部 Redis

使用与应用相同的库编号、用户名、认证和 TLS 策略。示例为 TLS 与 ACL，`--askpass` 交互输入密码。使用原有客户端证书时补齐证书和私钥路径。非 TLS、无 ACL 用户名或集群模式按实际连接方式调整，托管服务也可在控制台验证。

```bash
REDIS_ARGS=(-h redis.example.invalid -p 6379 -n 0 --tls --cacert /etc/sub2api/redis-ca.pem --user default --askpass)
s2ping() { redis-cli "${REDIS_ARGS[@]}" PING; }
s2ping
```

必须得到 `PONG`。提前确认是否与其他业务共享实例、是否可以单独恢复，并记录可用快照和保留期。共享实例禁止整库清空或原地覆盖。

### 1.4 核对基线

使用上面定义的函数，所有查询在应用实际 schema 下运行，模板通常为 `public`。

```bash
s2sql <<'SQL'
SELECT current_database(), current_user, current_schema(), pg_is_in_recovery(),
       current_setting('transaction_read_only'), pg_size_pretty(pg_database_size(current_database()));
SELECT filename FROM schema_migrations ORDER BY filename DESC LIMIT 8;
SELECT to_regclass('xray_nodes'), to_regclass('xray_subscriptions');
SELECT count(*) AS key_verifiers FROM security_secrets WHERE key='totp_encryption_key_sha256';
SELECT count(*) AS totp_ciphertexts FROM users WHERE coalesce(totp_secret_encrypted,'') <> '';
SELECT count(*) AS monitor_ciphertexts FROM channel_monitors WHERE coalesce(api_key_encrypted,'') <> '';
SELECT platform, type, count(*) FROM accounts WHERE platform='kiro' OR type='kiro' GROUP BY 1,2;
SELECT platform, count(*) FROM groups WHERE platform='kiro' GROUP BY 1;
SQL
```

预期主库 `pg_is_in_recovery()=f`、`transaction_read_only=off`。常规旧库最后一条应为 `255_recharge_record_numbers.sql`，没有 256 至 259 的记录、Xray 表和密钥校验值。若已存在部分变更、数据库为空或历史明显不符，暂停并核对连接、之前的升级尝试和备份。记录旧 Kiro 数据分布，特别留意 `platform='kiro'` 且类型不属于 `oauth/kiro` 的例外账号。

<a id="key"></a>
## 2. 在停旧服务前确认密钥

### 2.1 找到实际生效的值

`TOTP_ENCRYPTION_KEY` 同时用于 TOTP、Xray 和其他加密配置。它是 **64 个十六进制字符**，对应 32 字节。它与 `JWT_SECRET`、数据库密码无关。`0.2.28.1` 未配置时可能在每次启动生成临时值，不能假设旧卷里已有持久密钥。先在旧应用运行时检查来源，避免在错过恢复机会后才发现问题。

```bash
s2compose exec -T "$APP" sh -ec '
  dir=${DATA_DIR:-/app/data}
  printf "DATA_DIR=%s\n" "$dir"
  case "${TOTP_ENCRYPTION_KEY:-}" in
    "") echo "env key absent, check config.yaml and secret manager" ;;
    *[!0-9A-Fa-f]*) echo "invalid env key"; exit 1 ;;
    *) test "${#TOTP_ENCRYPTION_KEY}" -eq 64 && echo "env key format OK" || exit 1 ;;
  esac
  for file in config.yaml .installed .totp-encryption.key; do
    if test -e "$dir/$file"; then stat -c "%a %u:%g %n" "$dir/$file"; fi
  done
'
```

这条命令只能检查运行中容器的环境和文件元数据，不能证明密钥能解密数据。通过受控渠道检查实际加载的 `config.yaml` 中的 `totp.encryption_key`、原密钥管理系统及历史备份。在隔离副本中验证原登录、TOTP 和已加密的集成。旧 `standalone` 模板没有透传 `TOTP_ENCRYPTION_KEY`，单独在 `.env` 中找到变量不能证明它生效过。

| 现状 | 操作 |
| --- | --- |
| 旧环境显式配置过密钥 | 保留原值和来源，另存到受控密钥库。新版优先使用非空环境变量，其次为生效配置，再读取密钥文件。确认没有遗留环境变量覆盖正确文件 |
| 有旧 TOTP、Xray 或其他加密配置，但原密钥无法确认 | **暂停，不重启旧进程。** 恢复匹配的原密钥并在副本上验证。若旧版使用临时值且不可恢复，先安排另一条经验证的管理员登录路径，并逐项制定重新授权或重新配置方案 |
| 确认没有任何旧密文、没有指纹、没有旧密钥 | 单实例可允许新版在可写的持久目录生成 `.totp-encryption.key`，生成后立即另存。也可在首次启动前从密钥管理系统生成固定值，仅生成一次 |
| 多副本、只读根文件系统、临时卷或不支持硬链接的存储 | 首个实例启动前就向全部副本注入同一固定值。已有数据时必须沿用原值。应用的配置、安装标记和其他可写目录仍需按原要求挂载 |

只有环境变量和配置文件都未指定密钥时，新版才读取 `DATA_DIR/.totp-encryption.key`。未设置目录时 Docker 中通常为 `/app/data/.totp-encryption.key`。文件应为服务用户可读的普通文件，权限 `0600`，不要用符号链接替代。首次登记时程序只抽查 Xray 节点、订阅和用户 TOTP 的样本。还要人工核验渠道监控、备份、图片存储和插件等已启用功能。数据库中 `security_secrets.key='totp_encryption_key_sha256'` 只保存校验信息，无法从中恢复密钥。禁止删除该记录或用新密钥覆盖旧值来绕过检查。

### 2.2 只在需要时补充变量

常规直升无需新增 Kiro 变量。保留原 `AUTO_SETUP`、`SKIP_SETUP`、数据库、Redis、`JWT_SECRET`、运行模式、时区、端口和网关设置。旧文件未透传密钥、且确定通过环境注入时，**合并到原应用的 `environment`**。下例为列表形式，映射形式使用 `TOTP_ENCRYPTION_KEY: "${TOTP_ENCRYPTION_KEY:?missing original key}"`。使用配置文件或持久密钥文件时跳过该例。

```yaml
# services.<应用服务>.environment 的一个列表项
- TOTP_ENCRYPTION_KEY=${TOTP_ENCRYPTION_KEY:?missing original key}
```

| 选配项 | 作用与限制 |
| --- | --- |
| `KIRO_BOOTSTRAP_GROUP` | 留空不建组。指定如 `kiro` 时仅创建缺失的 Anthropic 组，已有同名其他平台组会导致启动失败 |
| `KIRO_BOOTSTRAP_MODELS` | 仅用于初始化分组，示例 `claude-*,auto`，必须同时指定组名。已有分组和账号绑定保留，账号仍需手工绑定 |
| `KIRO_DEFAULT_CREDIT_PRICE` | 新账号默认美元单价，缺省 `0.04`，允许 `0`。已有账号单独在管理端核对，修改默认值不会重新计价已有记录 |
| `KIRO_DEFAULT_MODEL_MAPPING` | 新账号默认别名映射，必须为 JSON 对象，例如 `{"alias":"upstream-id"}`。明确配置的账号值优先 |

若启用选配项，旧 Compose 中也需透传同名变量。建议先完成无附加变化的升级，再单独配置。分组初始化变量持续生效，删除组后下次启动可能重建。

<a id="stage"></a>
## 3. 预拉镜像、锁定旧版本并演练

### 3.1 保存原配置与实际运行镜像

预先准备已挂载、限制访问且加密的备份位置，位于部署目录之外。不要把备份提交入库。`.env`、应用文件和数据库都可能含凭据，按权限分开保管，并单独托管原密钥。以下适用于原生产目录为本地路径、已配置独立备份盘的主机。

```bash
BACKUP_ROOT=/mnt/backup/sub2api          # 改为实际安全备份位置
test -d "$BACKUP_ROOT"
df -h "$BACKUP_ROOT"
RUN=$(date -u +%Y%m%dT%H%M%SZ)
BACKUP=$(mktemp -d "$BACKUP_ROOT/upgrade-$RUN.XXXXXX")
printf 'backup=%s\n' "$BACKUP"
tar -czf "$BACKUP/deploy-before.tgz" -- "${FILES[@]}" "$ENV_FILE"
printf '%s\n' "$OLD_ID" > "$BACKUP/old-image.id"
OLD_LOCAL="sub2api-rollback:$RUN"
docker image tag "$OLD_ID" "$OLD_LOCAL"
docker image save -o "$BACKUP/old-image.tar" "$OLD_LOCAL"
printf '%s\n' "$OLD_LOCAL" > "$BACKUP/old-image.ref"
TARGET='whtkim/sub2api:0.2.28.3@sha256:fb4100d71f773d86d5be1b3b6c73655513765e9d5b46c1265070ab451724a836'
docker pull "$TARGET"
docker image inspect -f '{{.Os}}/{{.Architecture}} {{json .RepoDigests}}' "$TARGET"
docker run --rm --pull=never --network none --entrypoint /app/sub2api "$TARGET" -version
```

目标必须显示 `0.2.28.3` 和提交前缀 `9922143be`，支持 `linux/amd64`、`linux/arm64`。上面的版本命令没有挂载生产目录或连接业务网络。若跨架构运行，请在测试机先核对 `platform`。另存未包含在压缩包里的 `env_file`、外置配置、反向代理、证书、Secret 版本、定时任务、对象存储和其他挂载的恢复信息。冻结部署配置至维护结束。

### 3.2 恢复演练与窗口安排

1. 窗口前使用近期备份或线上一致性快照，在隔离环境按附录 B 演练。演练时不要提前执行第 4 节的生产停机命令。使用独立 PostgreSQL、独立 Redis、应用目录副本和相同的密钥来源，禁止访问真实支付、模型上游、邮件、Webhook 和计划任务目标。生产备份按敏感数据管理。
2. 在隔离网络里用旧镜像确认基线，再按第 5 至 6 节启动新版，记录迁移、验证和回退耗时。演练使用的快照不能替代最终停写备份。单独验证若恢复旧库，旧镜像仍可登录。
3. 按演练测算停写时间，至少包含排空长请求、最终备份、迁移、验收和完整回退的时间。明确回退负责人和最晚决策点。大库重点看 `usage_logs` 的大小、锁等待、WAL 和副本延迟。达不到窗口要求时先制定快照或按时间点恢复方案。

<a id="backup"></a>
## 4. 关闭写入，建立最终恢复点

### 4.1 排空和基线

在负载均衡或反向代理开启维护模式，保留内网验证通道。暂停自动发布、自动扩缩容、定时任务、充值与支付回调的写入方，确认回调可以重试。等待流式请求、计费队列和后台任务完成。停止所有连到同一业务库的旧应用和独立写入进程，**保留 PostgreSQL 和 Redis 运行**。下面的 `120` 是排空后的优雅退出时间示例。

```bash
s2compose stop -t 120 "$APP"
test "$(docker inspect -f '{{.State.Running}}' "$OLD_CID")" = false
s2sql <<'SQL'
SELECT clock_timestamp() AS freeze_at, pg_current_wal_lsn() AS freeze_lsn;
SELECT pid, state, now()-xact_start AS tx_age, wait_event_type, pg_blocking_pids(pid)
FROM pg_stat_activity WHERE datname=current_database() AND pid<>pg_backend_pid()
  AND (state IS DISTINCT FROM 'idle' OR xact_start IS NOT NULL);
SQL
```

记录冻结时间与 LSN。发现未结束的事务、旧副本或写入方时先处理。不要盲目终止会话。以下基线不输出凭据。额外保存运行方已有的财务对账报表、订单边界、关键用户余额及最近一笔成功请求编号，供放量和故障时核对。

```bash
s2baseline() {
  s2sql -At <<'SQL'
SELECT 'users', count(*) FROM users
UNION ALL SELECT 'admins', count(*) FROM users WHERE role='admin'
UNION ALL SELECT 'accounts', count(*) FROM accounts
UNION ALL SELECT 'groups', count(*) FROM groups
UNION ALL SELECT 'account_groups', count(*) FROM account_groups
UNION ALL SELECT 'api_keys', count(*) FROM api_keys
UNION ALL SELECT 'proxies', count(*) FROM proxies
UNION ALL SELECT 'usage_high_id', coalesce(max(id),0) FROM usage_logs
ORDER BY 1;
SQL
}
s2baseline > "$BACKUP/before.txt"
s2sql -At > "$BACKUP/kiro-before.txt" <<'SQL'
SELECT a.id, ag.group_id, a.proxy_id FROM accounts a
LEFT JOIN account_groups ag ON ag.account_id=a.id
WHERE (a.platform='kiro' AND a.type IN ('oauth','kiro'))
   OR (a.platform='anthropic' AND a.type='kiro')
ORDER BY 1,2,3;
SQL
```

### 4.2 PostgreSQL、应用目录与 Redis

应用目录按第 2 节改成实际持久路径。`docker cp` 支持已停止的容器，归档目录整体以包括隐藏文件。独立挂载的配置、证书、额外数据目录和密钥需另存，不能只依赖容器文件副本。使用单独的角色、扩展、自定义权限或表空间时，另备角色定义和恢复脚本，`pg_dump` 只备一座数据库。

```bash
DATA_PATH=/app/data
s2dump > "$BACKUP/db.dump"
test -s "$BACKUP/db.dump"
s2toc \
  < "$BACKUP/db.dump" > "$BACKUP/db.toc"
test -s "$BACKUP/db.toc"
docker cp "$OLD_CID:$DATA_PATH/." - | gzip -c > "$BACKUP/app-before.tgz"
tar -tzf "$BACKUP/app-before.tgz" > "$BACKUP/app-files.txt"
tar -tzf "$BACKUP/deploy-before.tgz" > /dev/null
```

在受限终端检查 `app-files.txt`，与第 2 节已有的 `config.yaml`、`.installed` 和密钥文件逐项核对。只读挂载、外置 Secret 需从原来源备份。不要在 PostgreSQL 运行时直接打包 `PGDATA` 作为可恢复的冷备。

**外部 Redis** 使用已配置的托管快照，或通知 Redis 运维方做持久化备份。等到状态可恢复。外部 PostgreSQL 同时建议记录快照或 PITR 的可恢复时间范围，确认覆盖停写时间。共享实例恢复时必须新建副本，禁止覆盖原实例。没有快照功能时，先确认数据仅为可重建缓存，并演练独立空实例重建。含待处理队列、会话或业务状态时必须先制定可验证的恢复办法。使用内置 Redis 时改用附录 A.2 的本地 RDB 步骤。

在备份目录保存 `recovery.txt`，记录冻结时间、LSN、主库标识、Redis 快照 ID 或恢复方案、原密钥版本与配置版本。不记录密码、密钥原文或带签名的 URL。检查文件完整性。

```bash
test -s "$BACKUP/recovery.txt"
(
  cd "$BACKUP"
  sha256sum db.dump recovery.txt app-before.tgz deploy-before.tgz old-image.tar \
    old-image.id old-image.ref before.txt kiro-before.txt > SHA256SUMS
  if test -s redis.rdb; then sha256sum redis.rdb >> SHA256SUMS; fi
  sha256sum -c SHA256SUMS
)
```

**继续条件。** 所有命令成功，归档可读，密钥已单独保存，最新恢复点已复制到独立受控存储并校验。`pg_restore --list` 只检查目录，不能证明可完整恢复。按附录 B 实际还原检查，或按已演练的托管快照流程验证。任何一步失败且新版尚未启动，按第 7.1 节恢复服务，重新安排窗口。

<a id="upgrade"></a>
## 5. 仅更新应用，启动单实例

### 5.1 更新原发布配置

在**原部署来源**里改应用服务的 `image` 一项。若由 CI、面板或环境变量维护，修改对应的固定版本，确保下次发布也保持此值。不要用这个片段替换完整文件。保留旧端口、卷、网络、依赖、启动命令及已有环境变量，按第 2 节处理密钥。

```yaml
services:
  sub2api:
    image: whtkim/sub2api:0.2.28.3@sha256:fb4100d71f773d86d5be1b3b6c73655513765e9d5b46c1265070ab451724a836
```

```bash
s2compose config -q
test "$(s2image)" = "$TARGET"
s2compose config --format json | jq -e --arg app "$APP" '
  .services[$app] | {
    connections: (.environment | {DATABASE_HOST,DATABASE_PORT,DATABASE_DBNAME,DATABASE_USER,
      DATABASE_SSLMODE,REDIS_HOST,REDIS_PORT,REDIS_DB,REDIS_ENABLE_TLS,DATA_DIR}),
    mounts: [.volumes[]? | {type,source,target,read_only}]
  }'
s2compose ps -a
s2sql -Atc 'SELECT 1'
s2ping
```

若镜像校验失败，单独运行 `s2image` 查看最终应用镜像，排查覆盖文件和 CI 注入。将上面的非敏感连接字段与第 1.1 节旧容器逐项比对。若值为 `null`，核对配置文件和外部注入。确认命名卷的实际名称、绑定目录、数据库和 Redis 均保持原样。下一条命令是数据库变更分界点。

```bash
s2compose up -d --no-deps --no-build --pull never --force-recreate "$APP"
s2compose ps -a "$APP"
NEW_CID=$(s2compose ps -aq "$APP")
docker inspect -f 'ref={{.Config.Image}} state={{.State.Status}} restarts={{.RestartCount}}' "$NEW_CID"
docker inspect -f '{{range .Mounts}}{{println .Type .Source "->" .Destination "rw=" .RW}}{{end}}' "$NEW_CID"
```

核对原挂载不变。在受控终端运行 `s2compose logs --tail=150 "$APP"` 查看错误，日志可能含敏感数据。避免反复重建。旧版与新版不能同时写入同一个库。

### 5.2 首次启动将执行的变更

程序按文件名排序，在 PostgreSQL 上获取迁移锁，核对 `schema_migrations` 校验和。下列迁移逐文件提交，无需手动导入 SQL。正常运行路径中 `InitEnt` 为迁移和后续密钥初始化设置约 10 分钟的共用超时，`SETUP_MIGRATION_TIMEOUT_SECONDS` 针对安装流程。应提前排查锁等待，并避免外部探针过早杀掉进程。

| 迁移 | 影响 |
| --- | --- |
| [256](../backend/migrations/256_xray_nodes.sql) | 创建 `xray_subscriptions`、`xray_nodes` 和索引，关联 `proxies` |
| [257](../backend/migrations/257_kiro_account_type.sql) | 旧 `kiro` 平台且类型为 `oauth` 或 `kiro` 的账号改为 `anthropic/kiro`。旧 `kiro` 组转到 `anthropic`。保留 ID、账号分组和代理关联 |
| [258](../backend/migrations/258_usage_log_kiro_credits.sql) | `usage_logs` 增加可空的 `kiro_credits` |
| [259](../backend/migrations/259_kiro_credit_price.sql) | 增加可空的 `kiro_credit_price`。仅对已有积分且缺单价的记录按 `0.04` 补单价、计算 `account_stats_cost` 并清空账号倍率。没有积分的旧记录不追算 |

迁移完成后才会校验或登记加密密钥、校验配置并按需初始化分组。因此出现密钥错误时，先查迁移记录。禁止删除历史迁移、修改校验和、手工重复执行脚本或重置安装标记。

<a id="verify"></a>
## 6. 验收通过再放量

### 6.1 版本、存活与数据库

等日志显示正常监听再执行。下面使用容器内部端口，无需临时向公网开放后台。

```bash
s2compose exec -T "$APP" /app/sub2api -version
s2compose exec -T "$APP" sh -ec '
  base="http://127.0.0.1:${SERVER_PORT:-8080}"
  wget -qO- "$base/health"
  echo
  wget -qO- "$base/setup/status"
  echo
'
s2sql <<'SQL'
SELECT filename FROM schema_migrations WHERE filename ~ '^25[6789]_' ORDER BY 1;
SELECT to_regclass('xray_nodes'), to_regclass('xray_subscriptions'), to_regclass('idx_xray_nodes_source');
SELECT column_name, data_type, is_nullable FROM information_schema.columns
WHERE table_schema=current_schema() AND table_name='usage_logs'
  AND column_name IN ('kiro_credits','kiro_credit_price') ORDER BY 1;
SELECT count(*) AS key_verifiers FROM security_secrets WHERE key='totp_encryption_key_sha256';
SELECT count(*) AS old_accounts FROM accounts WHERE platform='kiro' AND type IN ('oauth','kiro');
SELECT count(*) AS old_groups FROM groups WHERE platform='kiro';
SQL
s2baseline > "$BACKUP/after.txt"
diff -u "$BACKUP/before.txt" "$BACKUP/after.txt"
s2sql -At > "$BACKUP/kiro-after.txt" <<'SQL'
SELECT a.id, ag.group_id, a.proxy_id FROM accounts a
LEFT JOIN account_groups ag ON ag.account_id=a.id
WHERE a.platform='anthropic' AND a.type='kiro'
ORDER BY 1,2,3;
SQL
diff -u "$BACKUP/kiro-before.txt" "$BACKUP/kiro-after.txt"
```

| 检查 | 通过条件 |
| --- | --- |
| 镜像与 HTTP | 新版提交正确，无反复重启。`/health` 返回 `{"status":"ok"}`，`/setup/status` 中 `data.needs_setup=false` |
| 数据库 | 256、257、258、259 各一条。两张表和索引存在。两列均为 `double precision`、`YES`。校验记录恰好 1 条，两项旧平台计数均为 0 |
| 业务数据 | 两次 `diff` 均无输出。若明确启用了初始化组或简单模式自动建组，逐行核实预期差异。任何无法解释的数据变化都暂停放量 |

`/health` 仅反映 HTTP 服务在线。需用原管理员登录并验证数据库与缓存读写。再次检查挂载。若本次自动生成了密钥，在放流前将该**同一文件**纳入独立密钥备份，核对权限并在隔离副本测试恢复。记录密钥库版本即可，禁止输出原文。首个成功版本的应用文件与升级前归档分开保留。

```bash
# 仅当本次使用持久文件密钥，且 KEY_VAULT_DIR 指向独立受控的加密存储时执行
test -d "${KEY_VAULT_DIR:?set secure key backup directory}"
test ! -e "$KEY_VAULT_DIR/$RUN.key"
s2compose exec -T "$APP" sh -ec '
  file="${DATA_DIR:-/app/data}/.totp-encryption.key"
  test -f "$file" && test ! -L "$file" || exit 1
  test "$(stat -c %a "$file")" = 600
  grep -Eq "^[0-9a-fA-F]{64}$" "$file"
  cat "$file"
' > "$KEY_VAULT_DIR/$RUN.key"
chmod 600 "$KEY_VAULT_DIR/$RUN.key"
test -s "$KEY_VAULT_DIR/$RUN.key"
```

在维护窗口内，确认无新业务写入后，使用第 5 节同一条 `up --force-recreate` 命令再重建一次应用，重复第 6.1 节健康、迁移及基线检查。只在首次生成文件时执行上面的密钥备份，已存在的备份不要覆盖。复查密钥指纹仍正常、应用设置保留。

### 6.2 业务验收与放量

1. 使用旧管理员和一名已有用户验证登录。启用 TOTP 的用户完成二次验证。核对分组、余额、历史使用记录、充值流水及已配置的渠道监控和备份存储可用。
2. 通过真实入口与专用低配额测试 Key 调用 `GET /v1/models`，核对当前组允许的模型。用已有客户端发一条最小请求，检查流式返回和一条对应使用记录。不要把生产 Key 写入命令历史。实测会产生计费记录，登记请求 ID 和费用。
3. 使用 Kiro 时，在 **Anthropic → Kiro 账号** 检查代理、分组、上游模型、积分余额和积分单价。用实际可用的模型做一次测试。使用记录的费用明细应显示积分和单价，账号成本约等于实际积分乘以该次单价，允许数据库舍入。用户扣费仍按用户侧规则。缺少上游计量时积分为空、账号成本为 0，须排查计量，不能视作确认免费。
4. 使用 Xray 时，优先在已有测试节点验证延迟、出口 IP 和账号独立出口。在隔离环境验证新节点导入、重建后解密与订阅更新，避免生产验证覆盖现有节点。未启用 Kiro 或 Xray 时无需为了升级创建真实账号或导入订阅。
5. 多副本先恢复目标副本数并逐个检查版本和健康。逐步恢复入口、任务与回调，核对重试幂等。建议先小流量观察 15 至 30 分钟，比较升级前的 5xx、鉴权失败率、首字延迟、DB 锁等待、Redis 错误、余额和账单。异常超出约定阈值立即暂停放量。
6. 稳定后建立 **0.2.28.3 的首份数据库、应用数据和匹配密钥备份**。保留旧恢复点和旧镜像至过回退期，再按既有政策处置。将固定摘要写回长期维护的配置来源。

核对一条 Kiro 测试请求时，将示例编号换成这次的 `usage_logs.id`，避免全表扫描。

```sql
SELECT id, kiro_credits, kiro_credit_price, account_stats_cost, account_rate_multiplier,
       round((kiro_credits * kiro_credit_price)::numeric, 10) AS expected_cost
FROM usage_logs WHERE id = 123456;
```

<a id="rollback"></a>
## 7. 回滚决策与操作

出现启动循环、疑似连错库、密钥错误、数据差异、无法登录、计费异常或持续 5xx 时保持维护，停止放量。记录当前时间、容器版本、迁移记录、脱敏错误和最后一笔交易。**一旦执行过第 5 节的启动命令，默认数据库已发生变化。**

### 7.1 新版从未启动

若配置未动且原容器仍在，`s2compose start "$APP"` 即可。若已改发布配置，先将原配置、密钥引用和镜像完整还原。旧容器已被替换时按第 7.4 节重建旧应用。核验旧版登录、数据基线和请求，再恢复入口。不需要还原未变更的数据库。

### 7.2 已启动新版，仍在维护窗口

1. 停止全部新版应用及任务。执行 `s2compose stop -t 120 "$APP"`，核实无其他写入方。保存失败现场的应用文件与数据库快照，保留升级前备份。
2. 若仅为密钥注入、权限或连接配置问题，可修正原配置后重试 **0.2.28.3**，再做完整验收。核对原密钥，不能通过重新生成密钥解决。
3. 确需回退时，确认自冻结以来没有需要保留的新写入。对测试调用、支付回调和后台任务也要核对。按附录 B 把第 4 节备份恢复到**新库或新实例**，保留已升级库供调查。校验迁移停在旧基线、用户和绑定一致。
4. 在独立目录或新卷恢复旧应用文件。恢复旧配置版本和原密钥来源。将旧应用同时指向恢复库和匹配的 Redis。外部 PostgreSQL 按原模板修改 `DATABASE_HOST/PORT/DBNAME/USER/PASSWORD/SSLMODE` 对应项，Redis 调整 `REDIS_HOST/PORT/DB/USERNAME/PASSWORD/ENABLE_TLS` 对应项。还要检查 `config.yaml` 和上层 Secret 覆盖。连接池、后台任务和所有副本必须一致。
5. 专用 Redis 优先克隆匹配时间点的快照到新实例。若由运维确认仅有缓存，可切到已演练的空专用实例并让应用重建。共享 Redis 禁止 `FLUSHALL`、`FLUSHDB` 或整库原地恢复。恢复 RDB 时注意启用 AOF 的实例可能优先加载旧 AOF，须在干净的隔离实例验证 RDB 后再按原策略启用持久化。

### 7.3 已有新订单、用量或用户写入

立即重新停写，保留升级后库、日志和 Redis 快照。优先向前修复。必须回退时，由数据库和业务负责人按冻结时间、订单号、请求 ID 对账，核对充值、兑换、计费、余额、密钥变更与回调，并验证补录方案的幂等性。若无法确认新增写入如何保留，不得直接切到旧快照，也不要只改镜像。恢复后需再次核对账单和真实上游扣费。

### 7.4 重建旧应用

先校验备份。下面用可用的本地标签恢复**实际旧镜像**。将第 3 节保存的原 Compose 和配置解到隔离目录逐项比对，避免覆盖当前现场。用原项目名和原工作目录发布，防止相对挂载路径漂移。

```bash
(cd "$BACKUP" && sha256sum -c SHA256SUMS)
OLD_LOCAL=$(cat "$BACKUP/old-image.ref")
if ! docker image inspect "$OLD_LOCAL" >/dev/null 2>&1; then
  docker image load -i "$BACKUP/old-image.tar"
fi
test "$(docker image inspect -f '{{.Id}}' "$OLD_LOCAL")" = "$(cat "$BACKUP/old-image.id")"
docker run --rm --pull=never --network none --entrypoint /app/sub2api "$OLD_LOCAL" -version
printf 'rollback image=%s\n' "$OLD_LOCAL"
RESTORE_DIR=$(mktemp -d "$BACKUP/restore.XXXXXX")
mkdir "$RESTORE_DIR/deploy" "$RESTORE_DIR/data"
tar -xzf "$BACKUP/deploy-before.tgz" -C "$RESTORE_DIR/deploy"
tar -xpf "$BACKUP/app-before.tgz" -C "$RESTORE_DIR/data"
```

把已检查的应用文件恢复到新的持久路径或空命名卷，核对隐藏文件、属主、`0600` 私钥和只读挂载。保留原卷。将原应用 `image` 改为刚打印的旧标签，按 7.2 节修改恢复资源的引用。确认回退目标是原架构和正确数据库。完成手工切换配置后执行以下命令。

```bash
s2compose config -q
test "$(s2image)" = "$OLD_LOCAL"
s2compose up -d --no-deps --no-build --pull never --force-recreate "$APP"
s2compose ps -a "$APP"
s2compose exec -T "$APP" /app/sub2api -version
s2compose exec -T "$APP" sh -ec 'wget -qO- "http://127.0.0.1:${SERVER_PORT:-8080}/health"'
```

预期旧提交 `ae0cc3f01`，按第 1 节复查实际连接。将运维查询也切到恢复库，对比 `before.txt`。用旧管理员、已有 Key 和账务基线验收，恢复入口、回调与任务。多主机回退时每台都应能读取同一旧镜像。记录实际恢复目标，防止 CI 再次发布失败版本。

<a id="issues"></a>
## 8. 常见异常

| 现象 | 处理 |
| --- | --- |
| `restore the original TOTP_ENCRYPTION_KEY`、`cannot decrypt existing data` | 先查迁移进度。核对密钥库版本、环境变量、配置文件、隐藏文件、挂载及权限。用匹配数据库的原密钥恢复 |
| `expected a private regular file`、`permission denied`、`read-only file system` | 核对服务 UID、挂载读写、文件权限、底层磁盘和 inode。不要把密钥改为全局可读 |
| `checksum mismatch`、迁移超时、权限不足 | 核对历史版本和实际库。查事务与阻塞，联系 DBA 处理对象所有权、权限和连接池。不要修改 `schema_migrations` |
| 弹出安装页、用户为空 | 立刻停流，核查项目名、`DATA_DIR`、`config.yaml`、`.installed`、外部库名及挂载。禁止提交安装表单 |
| Redis `NOAUTH`、`WRONGPASS` 或 TLS 失败 | 核对 ACL 用户、密码引用、库编号、CA、DNS 和来源白名单，不在命令行打印密码 |
| 初始化组重名、模型映射格式错误 | 检查同名组的平台、分组与模型变量是否成对，映射须为 JSON 对象。先移除错误的可选配置 |
| Kiro 请求 503 或模型不可用 | 核对组为 Anthropic、账号类型为 Kiro、Key 所属组、账号关联、调度状态、代理、上游实际模型与白名单交集 |
| `/health` 成功但 API 出错 | 分别核查真实入口、鉴权、数据库连接、Redis、出口和上游。健康接口无法覆盖这些业务路径 |

<a id="platforms"></a>
## 附录 A · 只有一个依赖外置

保持第 1.1 节的实际 Compose 文件名、原网络和原服务名。**外置的一项仍用主流程，内置的一项才用下面的替代步骤。** 第 5 节仍只重建应用。不要把应用切到一个新建的默认数据库或默认 Redis。

### A.1 PostgreSQL 在原 Compose 项目内

以此段替代第 1.2 节，确认 `POSTGRES_DB` 与应用实际连接的库相同。第 4 节使用相同的函数名。数据库容器只执行客户端命令，保留原卷。恢复演练使用隔离环境和附录 B 的外部客户端，或在独立的恢复集群执行同等操作。

```bash
PG_SERVICE=postgres
s2compose exec -T "$PG_SERVICE" sh -ec 'df -h "$PGDATA"; pg_isready -U "$POSTGRES_USER" -d "$POSTGRES_DB"'
s2sql() {
  s2compose exec -T "$PG_SERVICE" sh -ec \
    'exec psql -X -v ON_ERROR_STOP=1 -U "$POSTGRES_USER" -d "$POSTGRES_DB" "$@"' sh "$@"
}
s2dump() {
  s2compose exec -T "$PG_SERVICE" sh -ec 'exec pg_dump -Fc -U "$POSTGRES_USER" -d "$POSTGRES_DB"'
}
s2toc() { s2compose exec -T "$PG_SERVICE" pg_restore --list; }
```

### A.2 Redis 在原 Compose 项目内

以此段替代第 1.3 节，确认返回 `PONG`。

```bash
REDIS_SERVICE=redis
s2ping() { s2compose exec -T "$REDIS_SERVICE" redis-cli PING; }
s2ping
```

第 4.2 节停写后、生成校验清单前再执行下面的快照操作。

下面适用于仓库模板中的**专用单机 Redis**，容器已使用 `REDISCLI_AUTH`。`--rdb` 会触发复制快照，提前评估内存、磁盘和权限。大型、共享、ACL 受限或托管实例使用服务商一致性备份，记录快照 ID、Redis DB 编号、实例和时间。

```bash
s2compose exec -T "$REDIS_SERVICE" sh -ec '
  snapshot=$(mktemp /tmp/sub2api-XXXXXX)
  trap "rm -f -- \"$snapshot\"" EXIT
  redis-cli --rdb "$snapshot" >&2
  redis-check-rdb "$snapshot" >&2
  cat "$snapshot"
' > "$BACKUP/redis.rdb"
test -s "$BACKUP/redis.rdb"
```

## 附录 B · 从逻辑备份恢复到独立空库

在隔离网络或独立恢复集群创建空库，使用 `template0`、与源库相同的编码和排序规则，预装必要扩展并分配正确的应用角色。用新的 libpq 服务名 `sub2api_restore` 指向该空库，恢复账号不应拥有生产库写权限。以下使用应用所有者恢复单一角色库。涉及多个角色、特殊授权或表空间时由 DBA 恢复对应所有权和 ACL，不能直接省略。托管快照恢复到新实例时跳过 `pg_restore`，仍需核对连接和业务基线。

```bash
RESTORE_PG='service=sub2api_restore'
RESTORE_DB=sub2api_restore_0281           # 改为已创建的独立空库名
s2restore_sql() { psql -X -w -v ON_ERROR_STOP=1 -d "$RESTORE_PG" "$@"; }
s2restore_sql -c 'SELECT inet_server_addr(), inet_server_port(), current_database(), current_user'
test "$(s2restore_sql -Atc 'SELECT current_database()')" = "$RESTORE_DB"
test "$(s2sql -Atc 'SELECT current_database()')" != "$RESTORE_DB"
test "$(s2restore_sql -Atc "SELECT count(*) FROM pg_tables WHERE schemaname NOT IN ('pg_catalog','information_schema')")" = 0
```

人工确认上一步输出的地址、库名、用户名确实属于恢复环境。检查备份校验和，恢复失败时保留错误并换全新空库重试。不要对生产使用 `--clean`。

```bash
pg_restore -w --exit-on-error --no-owner --no-acl -d "$RESTORE_PG" < "$BACKUP/db.dump"
s2restore_sql -c 'SELECT filename FROM schema_migrations ORDER BY filename DESC LIMIT 5'
(
  s2sql() { s2restore_sql "$@"; }
  s2baseline
) > "$BACKUP/restored.txt"
diff -u "$BACKUP/before.txt" "$BACKUP/restored.txt"
```

演练时给应用副本分配独立项目名、容器名、卷、网络和验证端口，禁止连接生产依赖。**检查应用目录副本中 `config.yaml` 保存的旧连接**，同时替换环境变量、配置文件、外部 Secret 和 Redis，确认网络策略阻止误连后才启动。用第 5 节和第 6 节验证升级。真正回退时使用第 7.4 节的旧应用，不要在恢复出的回退库上启动新版本。

## 附录 C · 发布测试与变更记录

2026 年 12 月 30 日的[隔离测试](./test-bootstrap.mjs)覆盖了新装、原卷重启、数据库备份恢复与错误密钥拒绝、从 `0.2.28.1` 保留账号和分组关系直升，以及从 `0.2.28.2` 保留 Xray 密文升级。新镜像 ARM64 原生、AMD64 模拟运行，旧镜像为 ARM64。使用合成数据，生产数据规模、外部数据库权限、证书、网络和计费需按本手册现场验收。

另用本地 ARM64 Compose 项目演练了外置依赖的主流程。PostgreSQL 18 和 Redis 8 在应用项目之外独立运行。旧库从迁移 255 直升至 259，账号分组关联和重建后的密钥均一致。回退时将数据库归档恢复到空库、Redis RDB 恢复到独立实例、应用目录恢复到新卷。原测试管理员在升级前、升级后和回退后均登录成功。本次没有连接生产环境，也未验证云厂商专有快照、生产 ACL 或实际支付链路。

[启动顺序](../backend/internal/repository/ent.go) · [密钥校验](../backend/internal/repository/encryption_key_bootstrap.go) · [Kiro 分组](../backend/internal/repository/kiro_group_bootstrap.go) · [Kiro 计费](../backend/internal/service/kiro_billing.go) · [外置依赖模板](./docker-compose.standalone.yml)

| 应记录的内容 | 执行人填写，敏感项仅填受控引用 |
| --- | --- |
| 变更编号、负责人、窗口、最晚回退时刻 | |
| 原项目、镜像、挂载、外部实例及密钥版本 | |
| 冻结时间、LSN、备份位置、快照 ID、恢复演练结果 | |
| 新镜像摘要、迁移 256 至 259、基线差异、登录与计费结果 | |
| 开放时间、观察结果、回退决定、新恢复点 | |
