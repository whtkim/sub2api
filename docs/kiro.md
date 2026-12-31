# Kiro 接入

本实现参考 [xiangking/sub2api-kiro](https://github.com/xiangking/sub2api-kiro/tree/9541e0e9fb64718c15581985c84807232536d39b) 的 Kiro 客户端、OAuth 和事件流转换代码（LGPL-3.0-or-later），适配本项目的平台清单、代理、调度及协议转换。

## 创建账号

1. 在「分组管理」选择 Anthropic 平台创建分组。需要固定走 Kiro 时，单独建组并仅绑定 Kiro 账号。
2. 在「账号管理」新建账号，选择 Anthropic 平台、Kiro 账号类型、对应分组和可选的代理。需要独立出口时，选择已在代理管理中配置的 Xray 节点。
3. 点击下一步，选择 AWS Builder ID、IAM Identity Center、Google、GitHub、Cognito 或导入凭据 JSON。Identity Center 还需填写组织的 AWS Start URL 和实际区域。
4. 使用设备授权时打开授权页并确认设备码。社交登录在本机使用 `http://127.0.0.1:49153/oauth/callback` 回调。浏览器和后端在不同机器或端口被占用时，可将完整回调地址粘贴回原弹窗，保留 code 和 state。授权会话保存在进程内，多实例部署需把同一会话的请求分配到同一实例。
5. 授权后使用账号测试确认模型可用，再为该分组创建 API 密钥。

手动导入示例（仅为占位符）：

```json
{
  "auth_method": "social",
  "refresh_token": "<Kiro refresh token>",
  "region": "us-east-1"
}
```

支持常见 camelCase 和 snake_case 令牌字段。OIDC 刷新需同时有 `client_id` 和 `client_secret`。仅导入 access token 的账号到期后需重新授权。请求和额度查询时会按需刷新。可通过凭据中的 `model_mapping` 补充或覆盖默认模型映射。请勿将真实凭据提交到代码库。

## 积分监控

账号列表的用量列通过账号代理查询上游 `getUsageLimits`，显示剩余积分、已用与总额、重置时间和最近更新时间。页面可见时每 3 分钟刷新一次，也可以手动刷新。关闭页面后停止轮询。积分包含有效的试用和赠送额度，不含超额付费上限。查询失败或没有积分数据时显示暂不可用，不会显示为零。网关本地用量和扣费仍单独记录。

[Kiro 模型目录](https://kiro.dev/docs/models/) 包含多家供应商。本项目用 Anthropic 兼容接口接入 Kiro，账号保存为 `platform=anthropic`、`type=kiro`。升级时迁移 257 原地转换旧账号和分组，保留原 ID、密钥关系和代理。

## 按上游成本扣费

1. 在「账号管理」编辑 Kiro 账号，核对「Kiro 积分单价（美元/积分）」。
2. 在「渠道管理」编辑该账号分组关联的渠道，在「基础设置」开启「Kiro 按上游成本计费」，填写大于零的「独立计费系数」并保存。系数 1 表示按成本扣费，1.5 表示按成本的 1.5 倍扣费。
3. 在「使用记录」查看每笔实扣和相对官方 API 的倍率。管理员还可在费用明细中查看积分、积分单价和账号成本。

此模式默认关闭。开启后，仅该渠道的 Kiro 请求使用独立系数，分组倍率、用户专属倍率和高峰倍率都不参与扣费。历史账单、其他账号类型和模型准入规则保持不变。

| 计算项 | 计算方式 | 示例 |
| --- | --- | --- |
| 账号成本 | 该请求的实际积分 × 账号积分单价 | 0.5 × $0.02 = $0.01 |
| 用户实扣 | 账号成本 × 渠道独立计费系数 | $0.01 × 1.5 = $0.015 |
| 展示倍率 | 用户实扣 ÷ 官方 API 参考费用 | $0.015 ÷ $0.06 = 0.25× |

参考费用按请求模型在项目标准价格目录中的价格和估算 Token 数计算，不使用渠道自定义价。Kiro 没有提供缓存读写 Token 明细时，参考费用按普通输入估算。倍率用于比较同样用量的费用，无法精确还原官方账单。

没有可用的官方参考价时仍按积分扣费，显示「暂无对比」。上游未返回积分时显示「未计量」，该笔不扣费。明确返回零积分时记录零费用，有参考价时显示 0.00×。正倍率低于 0.01× 时显示为 `<0.01×`。

## 请求

绑定 Kiro 分组的密钥可走标准 `POST /v1/messages`、`POST /v1/chat/completions`、`POST /v1/responses`。兼容前缀按 Anthropic 分组调度，混合组也可能选中其他类型账号。兼容接口包括 `GET /kiro/v1/models`、`POST /kiro/v1/messages` 和 `GET /kiro/v1/usage`。管理端账号额度来自 Kiro 的 getUsageLimits，与网关密钥用量分开。

```sh
curl --fail-with-body http://127.0.0.1:8080/kiro/v1/messages \
  -H "x-api-key: $SUB2API_KEY" \
  -H "anthropic-version: 2023-06-01" \
  -H "content-type: application/json" \
  -d '{"model":"claude-sonnet-4-6","max_tokens":128,"messages":[{"role":"user","content":"Reply with OK"}]}'
```

当前主要适配文本及工具调用。模型目录来自账号所在区域的 Kiro ListAvailableModels，按账号和代理缓存 5 分钟。查询失败可复用一小时内的成功结果。管理员可通过 `GET /api/v1/admin/accounts/:id/models?source=upstream` 强制刷新并查看原始 ID。目录可见性不保证每个模型都能通过当前协议调用。输入和输出 token 依据字符数估算，不能当作上游精确账单。生产使用前请以真实账号检查授权、额度、模型可用性、流式响应和计费。

### 排查 Kiro 分组提示模型不受支持

1. 在运维监控找到失败请求，核对实际分组。进入「账号管理」，点击该分组下 Kiro 账号的「更多 → 测试」，展开模型列表即可，无需发送测试消息。
2. 仅含 Kiro 账号的分组会按白名单过滤 `/v1/models`。例如，上游提供 `claude-opus-5.6` 时，`claude-opus-5-*` 会列出 `claude-opus-5-6`，`claude-*` 会保留上游原名。白名单和渠道定价都无法为账号增加上游未提供的模型。
3. 渠道开启「限制模型」且选择「以请求模型计费」时，定价应包含客户端提交的名称，例如 `claude-opus-5-6`。渠道可将它映射到同版本的 `claude-opus-5.6`。
4. 如果列表拉取失败，检查账号授权、区域和代理，并在服务日志中查找 `Kiro model catalog unavailable`。没有可用目录时，网关不会仅凭旧的内置模型表判定模型不存在。成功拉取的有效目录确实缺少该模型，且组内没有其他支持它的账号时，才会返回此类模型不支持的 404。
