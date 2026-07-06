# fk150 — 极简 Hyper-V 管理程序

复刻 150cn / adream.dll 的功能，单文件 Go 程序，零依赖。

## 特点

- **单文件**: 编译后只有一个 `fk150.exe`
- **零依赖**: 不需要 IIS、不需要 Python、不需要任何运行时
- **易部署**: 复制 exe + config.json 即可运行
- **易修改**: Go 源码清晰简洁，重新编译即可
- **双协议**: 同时支持主控兼容 (`/Adream.dll`) 和独立 API (`/api`)

## 功能

| 功能 | 主控命令 (act) | 独立 API (action) |
|---|---|---|
| 列出 VM | `list` | `list` |
| VM 详情 | `info` | `info` |
| 创建 VM | `create` | `create` |
| 创建空白 VM | `makevps` | `makevps` |
| 删除 VM | `delete` | `delete` |
| 启动 VM | `start` | `start` |
| 停止 VM | `stop` | `stop` |
| 重启 VM | `restart` | `restart` |
| 重装系统 | `installos` | `install` |
| 磁盘信息 | `diskinfo` | `diskinfo` |
| 内存信息 | `ram` | `meminfo` |
| 列出模板 | — | `templates` |

## 编译

### 环境要求

- Go 1.21+（下载：https://go.dev/dl/）

### 编译步骤

```bat
cd C:\fk150
build.bat
```

或手动：

```bat
go build -ldflags="-s -w" -o fk150.exe main.go
```

## 部署

### 1. 复制文件

将以下文件复制到目标服务器：

```
C:\fk150\
├── fk150.exe        # 编译生成的 exe
└── config.json      # 配置文件（可选）
```

### 2. 修改配置（可选）

编辑 `config.json`：

```json
{
  "port": 82,
  "vhd_path": "D:\\vhd",
  "template_path": "D:\\mupan",
  "default_memory_gb": 4,
  "default_cpu": 2,
  "default_network": "nat"
}
```

| 参数 | 说明 | 默认值 |
|---|---|---|
| `port` | 监听端口 | 82 |
| `vhd_path` | VHD 文件存放路径 | `D:\vhd` |
| `template_path` | 模板 VHDX 路径 | `D:\mupan` |
| `default_memory_gb` | 默认内存(GB) | 4 |
| `default_cpu` | 默认 CPU 核数 | 2 |
| `default_network` | 默认虚拟交换机 | `nat` |

### 3. 运行

```bat
# 以管理员身份运行（Hyper-V 需要权限）
fk150.exe
```

或创建 Windows 服务（推荐）：

```bat
# 使用 nssm 创建服务
nssm install fk150 "C:\fk150\fk150.exe"
nssm start fk150
```

### 4. 防火墙

如需限制访问，只允许主控 IP：

```powershell
# 只允许特定 IP 访问 82 端口
netsh advfirewall firewall add rule name="fk150" dir=in action=allow protocol=tcp localport=82 remoteip=主控IP
```

## API 使用

### 主控兼容 API

```bash
# 授权验证
curl -X POST http://服务器:82/Adream.dll -d "act=verify&id=12345"

# 列出 VM
curl -X POST http://服务器:82/Adream.dll -d "act=list&id=12345"

# 创建空白 VM
curl -X POST http://服务器:82/Adream.dll -d "act=makevps&vpsname=test-vm&cpunum=2&maxram=2048&maxspace=30&switchname=nat"

# 启动 VM
curl -X POST http://服务器:82/Adream.dll -d "act=start&vmname=test-vm"

# 停止 VM
curl -X POST http://服务器:82/Adream.dll -d "act=stop&vmname=test-vm&mode=Shutdown"

# 重启 VM
curl -X POST http://服务器:82/Adream.dll -d "act=restart&vmname=test-vm"

# 删除 VM
curl -X POST http://服务器:82/Adream.dll -d "act=delete&vmname=test-vm"

# 重装系统
curl -X POST http://服务器:82/Adream.dll -d "act=installos&vpsname=test-vm&oridir=D:\mupan\win2022.vhdx"

# 磁盘信息
curl -X POST http://服务器:82/Adream.dll -d "act=diskinfo&id=12345"

# 内存信息
curl -X POST http://服务器:82/Adream.dll -d "act=ram&id=12345"
```

### 独立管理 API

```bash
# 健康检查
curl http://服务器:82/api?action=health

# 列出 VM
curl http://服务器:82/api?action=list

# 创建 VM
curl -X POST http://服务器:82/api -H "Content-Type: application/json" -d '{"action":"create","name":"test-vm","template":"win2022","memory":4,"cpu":2}'

# 启动/停止/重启
curl -X POST http://服务器:82/api -d "action=start&name=test-vm"
curl -X POST http://服务器:82/api -d "action=stop&name=test-vm"
curl -X POST http://服务器:82/api -d "action=restart&name=test-vm"

# 重装系统
curl -X POST http://服务器:82/api -d "action=install&name=test-vm&template=win2022&ip=192.168.23.10"

# 列出模板
curl http://服务器:82/api?action=templates
```

## 响应格式

### 主控兼容响应

```json
{
  "status": "success",
  "authorized": true,
  "synkey": "legal",
  "version": "2.3.9",
  "id": "12345",
  "vms": [...]
}
```

### 独立 API 响应

```json
{
  "status": "success",
  "message": "ok",
  "data": { ... }
}
```

## 目录结构（源码）

```
C:\fk150\
├── main.go         # 全部源代码（~860行）
├── config.json     # 配置文件
├── go.mod          # Go 模块定义
├── build.bat       # 编译脚本
└── README.md       # 本文档
```

## 故障排查

### 1. 权限不足

确保以管理员身份运行，Hyper-V 操作需要管理员权限。

### 2. PowerShell 执行策略

```powershell
Set-ExecutionPolicy RemoteSigned -Scope LocalMachine
```

### 3. 模板找不到

确保 `config.json` 中的 `template_path` 指向正确的模板目录，且目录中有 `.vhdx` 文件。

### 4. 端口被占用

修改 `config.json` 中的 `port`，或停止占用 82 端口的程序。

## 修改功能

所有代码都在 `main.go` 一个文件中，结构清晰：

```
配置加载        → loadConfig()
PowerShell 执行 → runPS()
VM 操作         → listVMs(), createVM(), startVM(), stopVM() ...
JSON 响应       → jsonResponse(), successResponse(), errorResponse()
主控路由        → handleAdream()
独立 API 路由   → handleAPI()
主函数          → main()
```

修改后重新编译：

```bat
build.bat
```

## 与原版对比

| 特性 | 原版 150cn | fk150 |
|---|---|---|
| 文件数 | DLL + 配置 + 多个脚本 | 1 个 exe + 1 个 json |
| 依赖 | IIS + ISAPI 扩展 | 无 |
| 大小 | ~几 MB | ~8 MB |
| 运行方式 | IIS 托管 | 独立运行 |
| 修改难度 | 需要 C++ 编译 | 修改 Go 源码重新编译 |
| 排错 | 查看 IIS 日志 | 直接看控制台输出 |
