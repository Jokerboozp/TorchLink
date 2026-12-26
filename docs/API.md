# 接口清单

本文件由 `IOT_UPDATE_ROUTES=1 go test ./internal/httpapi -run TestRegisteredRoutesMatchSnapshot` 根据已注册路由生成，请勿手工编辑。“菜单”为可见该接口所需的菜单权限；“单独授权的操作”为角色与用户权限中需另外勾选的操作，“—”表示随菜单或登录状态授权。所有业务接口还受租户隔离与用户设备范围约束，开放接口 `/api/open/v1` 使用绑定用户的密钥，见 [设备接入与协议](INTEGRATION.md)。

## `/api/open/v1`

| 方法 | 路径 | 菜单 | 单独授权的操作 |
| --- | --- | --- | --- |
| `POST` | `/api/open/v1/ai/chat/stream` | 智能助手 | — |
| `POST` | `/api/open/v1/ai/chat` | 智能助手 | — |
| `GET` | `/api/open/v1/ai/workflows` | 智能助手 | — |
| `POST` | `/api/open/v1/alarms/:id/actions` | 告警中心 | — |
| `GET` | `/api/open/v1/alarms/:id` | 告警中心 | — |
| `GET` | `/api/open/v1/alarms` | 告警中心 | — |
| `POST` | `/api/open/v1/device-messages` | — | — |
| `GET` | `/api/open/v1/devices/:deviceId/latest` | 设备管理 | — |
| `GET` | `/api/open/v1/devices/:deviceId/properties/history` | 设备管理 | — |
| `GET` | `/api/open/v1/devices` | 设备管理 | — |
| `GET` | `/api/open/v1/me` | — | — |

## `/api/v1/access`

| 方法 | 路径 | 菜单 | 单独授权的操作 |
| --- | --- | --- | --- |
| `POST` | `/api/v1/access/api-keys/:id/rotate` | 用户与权限 | 轮换开放接口密钥 |
| `DELETE` | `/api/v1/access/api-keys/:id` | 用户与权限 | 删除开放接口密钥 |
| `PUT` | `/api/v1/access/api-keys/:id` | 用户与权限 | 编辑开放接口密钥 |
| `GET` | `/api/v1/access/api-keys` | 用户与权限 | — |
| `POST` | `/api/v1/access/api-keys` | 用户与权限 | 添加开放接口密钥 |
| `GET` | `/api/v1/access/audits` | 用户与权限 | — |
| `GET` | `/api/v1/access/device-options` | 用户与权限 | — |
| `GET` | `/api/v1/access/permissions` | 用户与权限 | — |
| `DELETE` | `/api/v1/access/roles/:id` | 用户与权限 | 删除角色 |
| `PUT` | `/api/v1/access/roles/:id` | 用户与权限 | 编辑角色 |
| `GET` | `/api/v1/access/roles` | 用户与权限 | — |
| `POST` | `/api/v1/access/roles` | 用户与权限 | 添加角色 |
| `POST` | `/api/v1/access/users/:id/password` | 用户与权限 | 重置用户密码 |
| `DELETE` | `/api/v1/access/users/:id` | 用户与权限 | 删除用户 |
| `PUT` | `/api/v1/access/users/:id` | 用户与权限 | 编辑用户 |
| `GET` | `/api/v1/access/users` | 用户与权限 | — |
| `POST` | `/api/v1/access/users` | 用户与权限 | 添加用户 |

## `/api/v1/ai`

| 方法 | 路径 | 菜单 | 单独授权的操作 |
| --- | --- | --- | --- |
| `GET` | `/api/v1/ai/alarm-analysis/:alarmId/progress/:jobId` | 告警中心 | — |
| `GET` | `/api/v1/ai/alarm-analysis/:alarmId/progress` | 告警中心 | — |
| `POST` | `/api/v1/ai/alarm-analysis/:alarmId/run` | 告警中心 | 执行告警研判 |
| `GET` | `/api/v1/ai/alarm-analysis/:alarmId` | 告警中心 | — |
| `POST` | `/api/v1/ai/chat/stream` | 智能助手 | 流式问答 |
| `POST` | `/api/v1/ai/chat` | 智能助手 | 发送提问 |
| `DELETE` | `/api/v1/ai/conversations/:id` | 智能助手 | — |
| `GET` | `/api/v1/ai/conversations/:id` | 智能助手 | — |
| `GET` | `/api/v1/ai/conversations` | 智能助手 | — |
| `GET` | `/api/v1/ai/embedding-config` | 模型管理 | — |
| `PUT` | `/api/v1/ai/embedding-config` | 模型管理 | 编辑模型管理 |
| `POST` | `/api/v1/ai/embedding-test` | 模型管理 | 新增 / 执行模型管理 |
| `POST` | `/api/v1/ai/health-inspection/pdf` | 智能巡检 | 下载报告 |
| `GET` | `/api/v1/ai/health-inspection/progress/:jobId` | 智能巡检 | — |
| `GET` | `/api/v1/ai/health-inspection/progress` | 智能巡检 | — |
| `POST` | `/api/v1/ai/health-inspection/reports/:jobId/actions` | 智能巡检 | 登记隐患整改与复查 |
| `DELETE` | `/api/v1/ai/health-inspection/reports/:jobId` | 智能巡检 | 删除巡检记录 |
| `GET` | `/api/v1/ai/health-inspection/reports/:jobId` | 智能巡检 | — |
| `GET` | `/api/v1/ai/health-inspection/reports` | 智能巡检 | — |
| `POST` | `/api/v1/ai/health-inspection/run` | 智能巡检 | 执行巡检 |
| `POST` | `/api/v1/ai/health-inspection` | 智能巡检 | 同步执行巡检 |
| `GET` | `/api/v1/ai/providers/config` | 模型管理 | — |
| `PUT` | `/api/v1/ai/providers/config` | 模型管理 | 编辑模型管理 |
| `POST` | `/api/v1/ai/providers/test` | 模型管理 | 连接测试 |
| `GET` | `/api/v1/ai/providers` | 模型管理 | — |
| `POST` | `/api/v1/ai/reports` | 智能助手 | 生成运维报告 |
| `POST` | `/api/v1/ai/rule-draft` | 告警规则 | 新增 / 执行告警规则 |
| `POST` | `/api/v1/ai/runs/:id/stop` | 模型管理 | 强制停止 AI 工作流 |
| `GET` | `/api/v1/ai/runs/history` | 模型管理 | 查看 AI 运行记录 |
| `GET` | `/api/v1/ai/runs/usage` | 模型管理 | 查看 AI 用量统计 |
| `GET` | `/api/v1/ai/runs` | 模型管理 | 查看运行中的 AI 工作流 |
| `POST` | `/api/v1/ai/workflows/:id/knowledge-binding/test` | 知识库 | 测试知识检索 |
| `GET` | `/api/v1/ai/workflows/:id/knowledge-binding` | 知识库 | — |
| `PUT` | `/api/v1/ai/workflows/:id/knowledge-binding` | 知识库 | 配置知识检索策略 |
| `DELETE` | `/api/v1/ai/workflows/:id` | 智能助手 | 删除智能体 |
| `PUT` | `/api/v1/ai/workflows/:id` | 智能助手 | 编辑 / 启停智能体 |
| `GET` | `/api/v1/ai/workflows/admin` | 智能助手 | 查看智能体配置 |
| `GET` | `/api/v1/ai/workflows` | 智能助手 | — |
| `POST` | `/api/v1/ai/workflows` | 智能助手 | 新建智能体 |

## `/api/v1/alarms`

| 方法 | 路径 | 菜单 | 单独授权的操作 |
| --- | --- | --- | --- |
| `POST` | `/api/v1/alarms/:id/actions` | 告警中心 | 处置告警 |
| `DELETE` | `/api/v1/alarms/:id/attachments/:attachmentId` | 告警中心 | 删除告警附件 |
| `GET` | `/api/v1/alarms/:id/attachments/:attachmentId` | 告警中心 | — |
| `POST` | `/api/v1/alarms/:id/attachments` | 告警中心 | 上传告警附件 |
| `POST` | `/api/v1/alarms/:id/cameras/:cameraId/record-clip` | 告警中心 | 联动摄像头报警短录像 |
| `POST` | `/api/v1/alarms/:id/cameras/:cameraId/snapshot` | 告警中心 | 联动摄像头抓拍存证 |
| `GET` | `/api/v1/alarms/:id/cameras` | 告警中心 | — |
| `POST` | `/api/v1/alarms/:id/disposition` | 告警中心 | 填写告警核实结论 |
| `GET` | `/api/v1/alarms/:id/location-plan` | 告警中心 | — |
| `POST` | `/api/v1/alarms/:id/notifications/:taskId/retry` | 告警中心 | 补发失败通知 |
| `GET` | `/api/v1/alarms/:id/notifications` | 告警中心 | — |
| `DELETE` | `/api/v1/alarms/:id` | 告警中心 | 删除告警中心 |
| `GET` | `/api/v1/alarms/:id` | 告警中心 | — |
| `POST` | `/api/v1/alarms/batch-actions` | 告警中心 | 批量处置告警 |
| `GET` | `/api/v1/alarms/export` | 告警中心 | 导出告警 |
| `GET` | `/api/v1/alarms/notifications/failed` | 告警中心 | — |
| `GET` | `/api/v1/alarms/reports/monthly` | 告警中心 | 下载告警月报 |
| `GET` | `/api/v1/alarms/statistics/ai-analysis` | 告警中心 | — |
| `GET` | `/api/v1/alarms/statistics/disposition` | 告警中心 | — |
| `GET` | `/api/v1/alarms` | 告警中心 | — |

## `/api/v1/auth`

| 方法 | 路径 | 菜单 | 单独授权的操作 |
| --- | --- | --- | --- |
| `POST` | `/api/v1/auth/login` | — | — |
| `GET` | `/api/v1/auth/me` | — | — |
| `POST` | `/api/v1/auth/password` | — | — |

## `/api/v1/cameras`

| 方法 | 路径 | 菜单 | 单独授权的操作 |
| --- | --- | --- | --- |
| `GET` | `/api/v1/cameras/:id/bindings` | 视频监控 | — |
| `PUT` | `/api/v1/cameras/:id/bindings` | 视频监控 | 配置报警联动绑定 |
| `POST` | `/api/v1/cameras/:id/play-session` | 视频监控 | — |
| `POST` | `/api/v1/cameras/:id/playback-session` | 视频监控 | 发起国标录像回放 |
| `POST` | `/api/v1/cameras/:id/ptz` | 视频监控 | 国标云台控制 |
| `GET` | `/api/v1/cameras/:id/recordings` | 视频监控 | — |
| `POST` | `/api/v1/cameras/:id/test` | 视频监控 | 测试摄像头连通性 |
| `DELETE` | `/api/v1/cameras/:id` | 视频监控 | 删除摄像头 |
| `GET` | `/api/v1/cameras/:id` | 视频监控 | — |
| `PUT` | `/api/v1/cameras/:id` | 视频监控 | 编辑摄像头 |
| `POST` | `/api/v1/cameras/gb-devices/:id/sync-catalog` | 视频监控 | 同步国标通道目录 |
| `DELETE` | `/api/v1/cameras/gb-devices/:id` | 视频监控 | 删除国标设备 |
| `PUT` | `/api/v1/cameras/gb-devices/:id` | 视频监控 | 编辑国标设备 |
| `GET` | `/api/v1/cameras/gb-devices` | 视频监控 | — |
| `POST` | `/api/v1/cameras/gb-devices` | 视频监控 | 登记国标设备 |
| `GET` | `/api/v1/cameras/stream/flv` | 视频监控 | — |
| `POST` | `/api/v1/cameras/stream/webrtc` | 视频监控 | — |
| `GET` | `/api/v1/cameras` | 视频监控 | — |
| `POST` | `/api/v1/cameras` | 视频监控 | 新增摄像头 |

## `/api/v1/capabilities`

| 方法 | 路径 | 菜单 | 单独授权的操作 |
| --- | --- | --- | --- |
| `GET` | `/api/v1/capabilities` | — | — |

## `/api/v1/connectors`

| 方法 | 路径 | 菜单 | 单独授权的操作 |
| --- | --- | --- | --- |
| `GET` | `/api/v1/connectors/types` | 平台接入点 | — |
| `GET` | `/api/v1/connectors` | 平台接入点 | — |

## `/api/v1/dashboard`

| 方法 | 路径 | 菜单 | 单独授权的操作 |
| --- | --- | --- | --- |
| `GET` | `/api/v1/dashboard` | 运行总览 | — |

## `/api/v1/device-ingest`

| 方法 | 路径 | 菜单 | 单独授权的操作 |
| --- | --- | --- | --- |
| `POST` | `/api/v1/device-ingest/:deviceId` | — | — |
| `POST` | `/api/v1/device-ingest/standard/:tenantId/:productId/:deviceId/:kind` | — | — |

## `/api/v1/device-mqtt`

| 方法 | 路径 | 菜单 | 单独授权的操作 |
| --- | --- | --- | --- |
| `POST` | `/api/v1/device-mqtt/token` | — | — |

## `/api/v1/device-registry`

| 方法 | 路径 | 菜单 | 单独授权的操作 |
| --- | --- | --- | --- |
| `GET` | `/api/v1/device-registry/:id/children` | 设备管理 | — |
| `POST` | `/api/v1/device-registry/:id/children` | 设备管理 | 登记子设备 |
| `GET` | `/api/v1/device-registry/:id/commands` | 设备管理 | — |
| `POST` | `/api/v1/device-registry/:id/commands` | 设备管理 | 设备控制 |
| `GET` | `/api/v1/device-registry/:id/connection` | 设备管理 | — |
| `DELETE` | `/api/v1/device-registry/:id/credentials` | 设备管理 | 停用设备凭据 |
| `POST` | `/api/v1/device-registry/:id/credentials` | 设备管理 | 轮换设备凭据 |
| `POST` | `/api/v1/device-registry/:id/debug` | 模拟设备测试 | 发送测试报文 |
| `GET` | `/api/v1/device-registry/:id/history` | 设备管理 | — |
| `GET` | `/api/v1/device-registry/:id/signals` | 设备管理 | — |
| `GET` | `/api/v1/device-registry/:id/verification` | 设备管理 | — |
| `POST` | `/api/v1/device-registry/:id/verification` | 设备管理 | 执行首台验证 |
| `DELETE` | `/api/v1/device-registry/:id` | 设备管理 | 删除设备 |
| `PUT` | `/api/v1/device-registry/:id` | 设备管理 | 编辑设备信息 |
| `POST` | `/api/v1/device-registry/batch` | 设备管理 | 批量操作设备 |
| `GET` | `/api/v1/device-registry` | 设备管理 | — |
| `POST` | `/api/v1/device-registry` | 设备管理 | 登记新设备 |

## `/api/v1/device-states`

| 方法 | 路径 | 菜单 | 单独授权的操作 |
| --- | --- | --- | --- |
| `POST` | `/api/v1/device-states` | 设备管理 | 上报设备状态事件 |

## `/api/v1/devices`

| 方法 | 路径 | 菜单 | 单独授权的操作 |
| --- | --- | --- | --- |
| `GET` | `/api/v1/devices/:deviceId/latest` | 设备管理 | — |
| `GET` | `/api/v1/devices/:deviceId/properties/history` | 设备管理 | — |
| `GET` | `/api/v1/devices` | 设备管理 | — |

## `/api/v1/discovered-devices`

| 方法 | 路径 | 菜单 | 单独授权的操作 |
| --- | --- | --- | --- |
| `POST` | `/api/v1/discovered-devices/:id/register` | 设备管理 | 登记已发现设备 |

## `/api/v1/events`

| 方法 | 路径 | 菜单 | 单独授权的操作 |
| --- | --- | --- | --- |
| `GET` | `/api/v1/events` | — | — |

## `/api/v1/knowledge`

| 方法 | 路径 | 菜单 | 单独授权的操作 |
| --- | --- | --- | --- |
| `POST` | `/api/v1/knowledge/documents/:id/retry` | 知识库 | 新增 / 执行知识库 |
| `DELETE` | `/api/v1/knowledge/documents/:id` | 知识库 | 删除知识库 |
| `GET` | `/api/v1/knowledge/documents/:id` | 知识库 | — |
| `GET` | `/api/v1/knowledge/documents` | 知识库 | — |
| `POST` | `/api/v1/knowledge/documents` | 知识库 | 新增 / 执行知识库 |
| `POST` | `/api/v1/knowledge/seeds/fire-safety` | 知识库 | 导入内置消防排查知识包 |

## `/api/v1/mqtt`

| 方法 | 路径 | 菜单 | 单独授权的操作 |
| --- | --- | --- | --- |
| `POST` | `/api/v1/mqtt/token` | — | — |

## `/api/v1/notifications`

| 方法 | 路径 | 菜单 | 单独授权的操作 |
| --- | --- | --- | --- |
| `POST` | `/api/v1/notifications/channels/:id/test` | 告警通知 | 连接测试 |
| `DELETE` | `/api/v1/notifications/channels/:id` | 告警通知 | 删除告警通知 |
| `PUT` | `/api/v1/notifications/channels/:id` | 告警通知 | 编辑告警通知 |
| `GET` | `/api/v1/notifications/channels` | 告警通知 | — |
| `POST` | `/api/v1/notifications/channels` | 告警通知 | 新增 / 执行告警通知 |
| `GET` | `/api/v1/notifications/options` | 告警通知 | — |
| `DELETE` | `/api/v1/notifications/policies/:id` | 告警通知 | 删除告警通知 |
| `PUT` | `/api/v1/notifications/policies/:id` | 告警通知 | 编辑告警通知 |
| `GET` | `/api/v1/notifications/policies` | 告警通知 | — |
| `POST` | `/api/v1/notifications/policies` | 告警通知 | 新增 / 执行告警通知 |

## `/api/v1/onboarding`

| 方法 | 路径 | 菜单 | 单独授权的操作 |
| --- | --- | --- | --- |
| `POST` | `/api/v1/onboarding/batches/:id/credentials` | 设备管理 | — |
| `POST` | `/api/v1/onboarding/batches/:id/retry` | 设备管理 | — |
| `GET` | `/api/v1/onboarding/batches/:id` | 设备管理 | — |
| `POST` | `/api/v1/onboarding/batches/preflight` | 设备管理 | — |
| `GET` | `/api/v1/onboarding/batches` | 设备管理 | — |
| `POST` | `/api/v1/onboarding/batches` | 设备管理 | — |
| `GET` | `/api/v1/onboarding/drafts/:id` | 设备管理 | — |
| `PUT` | `/api/v1/onboarding/drafts/:id` | 设备管理 | — |
| `GET` | `/api/v1/onboarding/drafts` | 设备管理 | — |
| `GET` | `/api/v1/onboarding/preflight` | 设备管理 | — |
| `POST` | `/api/v1/onboarding` | 设备管理 | — |

## `/api/v1/products`

| 方法 | 路径 | 菜单 | 单独授权的操作 |
| --- | --- | --- | --- |
| `DELETE` | `/api/v1/products/:id` | 设备模板 | 删除设备模板 |
| `PUT` | `/api/v1/products/:id` | 设备模板 | 编辑设备模板 |
| `POST` | `/api/v1/products/batch` | 设备模板 | 批量操作设备模板 |
| `GET` | `/api/v1/products/protocol-binding-check` | 设备模板 | — |
| `GET` | `/api/v1/products` | 设备模板 | — |
| `POST` | `/api/v1/products` | 设备模板 | 新增 / 执行设备模板 |

## `/api/v1/raw-messages`

| 方法 | 路径 | 菜单 | 单独授权的操作 |
| --- | --- | --- | --- |
| `GET` | `/api/v1/raw-messages/:id/download` | 原始报文 | 下载报文 |
| `GET` | `/api/v1/raw-messages/:id` | 原始报文 | — |
| `POST` | `/api/v1/raw-messages/download` | 原始报文 | 下载报文 |
| `POST` | `/api/v1/raw-messages/replay` | 原始报文 | 回放报文 |
| `GET` | `/api/v1/raw-messages` | 原始报文 | — |
| `POST` | `/api/v1/raw-messages` | 原始报文 | 新增 / 执行原始报文 |

## `/api/v1/replays`

| 方法 | 路径 | 菜单 | 单独授权的操作 |
| --- | --- | --- | --- |
| `POST` | `/api/v1/replays/:id/cancel` | 原始报文 | 回放报文 |
| `GET` | `/api/v1/replays/:id` | 原始报文 | — |
| `GET` | `/api/v1/replays` | 原始报文 | — |

## `/api/v1/reports`

| 方法 | 路径 | 菜单 | 单独授权的操作 |
| --- | --- | --- | --- |
| `GET` | `/api/v1/reports/fire-compliance` | 告警中心 | — |

## `/api/v1/rules`

| 方法 | 路径 | 菜单 | 单独授权的操作 |
| --- | --- | --- | --- |
| `DELETE` | `/api/v1/rules/:id` | 告警规则 | 删除告警规则 |
| `PUT` | `/api/v1/rules/:id` | 告警规则 | 编辑告警规则 |
| `GET` | `/api/v1/rules/fields` | 告警规则 | — |
| `POST` | `/api/v1/rules/preview` | 告警规则 | 试算设备历史规则 |
| `GET` | `/api/v1/rules` | 告警规则 | — |
| `POST` | `/api/v1/rules` | 告警规则 | 新增 / 执行告警规则 |

## `/api/v1/sites`

| 方法 | 路径 | 菜单 | 单独授权的操作 |
| --- | --- | --- | --- |
| `DELETE` | `/api/v1/sites/buildings/:id` | 单位建筑 | 删除建筑 |
| `PUT` | `/api/v1/sites/buildings/:id` | 单位建筑 | 编辑建筑 |
| `POST` | `/api/v1/sites/buildings` | 单位建筑 | 新增建筑 |
| `GET` | `/api/v1/sites/floors/:id/monitor` | 平面监控 | — |
| `GET` | `/api/v1/sites/floors/:id/plan` | 单位建筑 | — |
| `PUT` | `/api/v1/sites/floors/:id/plan` | 单位建筑 | 上传楼层平面图 |
| `DELETE` | `/api/v1/sites/floors/:id` | 单位建筑 | 删除楼层 |
| `PUT` | `/api/v1/sites/floors/:id` | 单位建筑 | 编辑楼层 |
| `POST` | `/api/v1/sites/floors` | 单位建筑 | 新增楼层 |
| `GET` | `/api/v1/sites/import-template` | 单位建筑 | — |
| `POST` | `/api/v1/sites/import` | 单位建筑 | 批量导入单位与点位 |
| `DELETE` | `/api/v1/sites/points/:id` | 单位建筑 | 删除设备点位 |
| `PUT` | `/api/v1/sites/points/:id` | 单位建筑 | 编辑设备点位 |
| `POST` | `/api/v1/sites/points` | 单位建筑 | 新增设备点位 |
| `DELETE` | `/api/v1/sites/units/:id` | 单位建筑 | 删除单位 |
| `PUT` | `/api/v1/sites/units/:id` | 单位建筑 | 编辑单位 |
| `POST` | `/api/v1/sites/units` | 单位建筑 | 新增单位 |
| `GET` | `/api/v1/sites` | 单位建筑 | — |

## `/api/v1/test-devices`

| 方法 | 路径 | 菜单 | 单独授权的操作 |
| --- | --- | --- | --- |
| `POST` | `/api/v1/test-devices/provision` | 模拟设备测试 | 连接测试 |

## `/api/v2/device-access-profiles`

| 方法 | 路径 | 菜单 | 单独授权的操作 |
| --- | --- | --- | --- |
| `POST` | `/api/v2/device-access-profiles/:id/devices/:deviceId/commands` | 协议开发 | 设备控制 |
| `POST` | `/api/v2/device-access-profiles/:id/test` | 协议开发 | 连接测试 |
| `DELETE` | `/api/v2/device-access-profiles/:id` | 协议开发 | 删除接入配置 |
| `PUT` | `/api/v2/device-access-profiles/:id` | 协议开发 | 编辑接入配置 |
| `GET` | `/api/v2/device-access-profiles` | 协议开发 | — |
| `POST` | `/api/v2/device-access-profiles` | 协议开发 | 新增接入配置 |

## `/api/v2/products`

| 方法 | 路径 | 菜单 | 单独授权的操作 |
| --- | --- | --- | --- |
| `GET` | `/api/v2/products/:id/protocol-binding/impact` | 设备模板 | — |
| `POST` | `/api/v2/products/:id/protocol-binding/rollback` | 设备模板 | 回滚 |
| `GET` | `/api/v2/products/:id/protocol-binding` | 设备模板 | — |
| `POST` | `/api/v2/products/:id/protocol-binding` | 设备模板 | 绑定协议 |

## `/api/v2/protocols`

| 方法 | 路径 | 菜单 | 单独授权的操作 |
| --- | --- | --- | --- |
| `POST` | `/api/v2/protocols/:id/package-releases` | 协议开发 | 上传制品 |
| `GET` | `/api/v2/protocols/:id/releases/:version/package` | 协议开发 | 下载制品 |
| `POST` | `/api/v2/protocols/:id/releases/:version/preview` | 协议开发 | 解析测试 |
| `POST` | `/api/v2/protocols/:id/releases/:version/publish` | 协议开发 | 发布 |
| `POST` | `/api/v2/protocols/:id/releases/:version/regress` | 协议开发 | 历史原文回归测试 |
| `DELETE` | `/api/v2/protocols/:id/releases/:version` | 协议开发 | 删除协议版本 |
| `GET` | `/api/v2/protocols/:id/releases` | 协议开发 | — |
| `DELETE` | `/api/v2/protocols/:id` | 协议开发 | 删除协议开发 |
| `POST` | `/api/v2/protocols/packages` | 协议开发 | 上传协议包 |
| `GET` | `/api/v2/protocols` | 协议开发 | — |

## `/health`

| 方法 | 路径 | 菜单 | 单独授权的操作 |
| --- | --- | --- | --- |
| `GET` | `/health/live` | — | — |
| `GET` | `/health/ready` | — | — |

## `/internal`

| 方法 | 路径 | 菜单 | 单独授权的操作 |
| --- | --- | --- | --- |
| `POST` | `/internal/zlm/hooks/:event` | — | — |

## `/mcp`

| 方法 | 路径 | 菜单 | 单独授权的操作 |
| --- | --- | --- | --- |
| `POST` | `/mcp/workflow` | — | — |
| `DELETE` | `/mcp` | — | — |
| `GET` | `/mcp` | — | — |
| `POST` | `/mcp` | — | — |

## `/metrics`

| 方法 | 路径 | 菜单 | 单独授权的操作 |
| --- | --- | --- | --- |
| `GET` | `/metrics` | — | — |
