# Topapis AsyncGW Image 接口字段

## 协议身份

- 插件 ID：`topapis-asyncgw-image`。
- Provider ID：`topapis-asyncgw-image`。
- 能力：`image`。
- 默认 Base URL：`http://10.10.10.10:18087`（AsyncGW 网关，可换成任意部署地址）。
- 鉴权驱动：`bearer`，凭据取自渠道配置的 `apiKey`（new-api 令牌）。
- 创建：`POST /v1/async/images/generations`（无参考图）或 `POST /v1/async/images/edits`（有参考图）。
- 轮询：`GET /v1/async/jobs/{{taskId}}`。
- 生命周期：异步任务，创建即返回 `job_id`。

## 配置字段

| 字段 | 类型 | 必填 | 含义 |
| --- | --- | --- | --- |
| `apiKey` | secret | 是 | new-api 令牌（`sk-...`），由网关校验归属与额度。 |

## 统一字段映射

| 统一字段 | 类型 | 必填 | 上游映射 | 说明 |
| --- | --- | --- | --- | --- |
| `model` | string | 是 | `model` | 图片模型 ID。 |
| `prompt` | string | 是 | `prompt` | 图片提示词。 |
| `images` | media[] | 否 | `image_urls` | 参考图，以 URL 传递，由网关自行拉取；画布不传输图片字节。 |
| `imageCount` | integer | 否 | `n` | 输出数量。 |
| `aspectRatio` | string | 否 | `size` | 比例或尺寸（`1:1`、`1024x1024`）。 |
| `resolution` | string | 否 | `quality` | 分辨率档位，语义按渠道说明。 |
| `quality` | string | 否 | `quality` | 质量档位。 |
| `providerOptions` | object | 否 | `provider-specific fields` | 插件命名空间内的厂商扩展字段。 |

## 上游请求模板逐字段清单

下表由插件请求模板生成，覆盖 body 与路径中的每个字段。

| 上游位置 | 值或转换表达式 |
| --- | --- |
| `create.method` | `"POST"` |
| `create.path` | `"/v1/async/images/edits"` |
| `create.pathTemplate` | `{"$if":{"condition":{"$gt":[{"$len":{"$ref":"request.images"}},0]},"then":"/v1/async/images/edits","else":"/v1/async/images/generations"}}` |
| `create.contentType` | `"application/json"` |
| `create.body.model` | `{"$omitEmpty":{"$ref":"request.model"}}` |
| `create.body.prompt` | `{"$omitEmpty":{"$ref":"request.prompt"}}` |
| `create.body.n` | `{"$omitEmpty":{"$ref":"request.imageCount"}}` |
| `create.body.size` | `{"$omitEmpty":{"$ref":"request.aspectRatio"}}` |
| `create.body.quality` | `{"$omitEmpty":{"$ref":"request.quality"}}` |
| `create.body.image_urls` | `{"$map":{"as":"media","from":{"$ref":"request.images"},"in":{"$if":{"condition":{"$ref":"media.dataUrl"},"then":{"$ref":"media.dataUrl"},"else":{"$ref":"media.url"}}}}}` |
| `poll.method` | `"GET"` |
| `poll.path` | `"/v1/async/jobs/{{taskId}}"` |

`image_urls` 优先取 `media.dataUrl`，回落 `media.url`；两者都由网关侧下载，宿主不代理图片字节。

## Provider 扩展键

`providerOptions` 内的键原样并入请求体，命名冲突时以显式模板字段为准。当前模板未声明额外枚举键，扩展字段由渠道在上游能力范围内自行约定。

## 响应映射逐字段清单

| 响应字段 | 取值表达式 | 说明 |
| --- | --- | --- |
| `taskId` | `{"$coalesce":[{"$ref":"response.job_id"},{"$ref":"response.task_id"},{"$ref":"taskId"}]}` | 创建响应返回的任务 ID。 |
| `status` | `{"$coalesce":[{"$ref":"response.status"},"queued"]}` | `queued` / `running` / `completed` / `failed`；缺省按 `queued`。 |
| `message` | `{"$coalesce":[{"$ref":"response.error"},{"$ref":"response.message"}]}` | 失败原因或进度说明。 |
| `images` | `{"$ref":"response.data"}` | 完成后的图片数组，元素含图片 URL。 |
| `errorPaths` | `["error.message"]` | 上游错误信息路径。 |
| `resultEphemeral` | `true` | 结果在网关保留 24 小时，宿主需及时转存。 |

## 响应与错误

创建成功返回 `job_id` 与初始状态；轮询返回 `status` 与 `data`。失败时按 `error.message` 提取原因。由于 `resultEphemeral` 为真，宿主必须在任务完成后立即下载并落库或转存对象存储，否则超过网关保留期会取不到产物。HTTP 4xx 视为参数或鉴权错误，5xx 视为上游或网关故障，可按幂等键做有限重试。

## 兼容边界

本插件为声明式协议，不含可执行运行时。适用于以 URL 拉图、异步轮询为交互形态的网关；不适用于需要同步返回 base64、multipart 直传或取消接口的上游。`resolution` 与 `quality` 同时映射到 `quality`，配置时仅启用其一，避免语义覆盖。

<!-- YINGCE_MANIFEST_CONTRACT_START -->
## Manifest 完整接口定义

以下 JSON 与插件包内实际 `manifest.json` 逐字段一致，覆盖插件身份、权限、配置、鉴权、参数、创建、轮询与响应映射。`documentation` 字段的值就是当前完整文档；为避免文档在自身内部无限递归，JSON 中仅用等义占位文本表示正文。

```json
{{MANIFEST_CONTRACT_JSON}}
```
<!-- YINGCE_MANIFEST_CONTRACT_END -->
