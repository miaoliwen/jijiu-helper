# 急救教育平台 · 批量自测助手（Go 版）

用 [MyGo](https://github.com/egoist/mygo) 原生 UI 写的批量版「在线自测助手」。
旧版 `python-gui/jijiu_exam_gui.py` 一次只能登录一个账号、手动点两次按钮；这一版把
「登录 → 查次数 → 取卷 → 校验答案键 → 逐题暂存 → 交卷」整条流程做成可并发的批量任务，
多账号一次跑完，并保留旧版的全部关键规则：

- 答案键校验不通过时禁止交卷（校验规则与旧版一致：非空、仅 A-Z、不越界、无重复字母）。
- 交卷前弹窗确认；批量模式下确认框列出账号数、并发、暂存间隔、目标和是否仅取卷。
- 每次取卷、交卷的原始响应落盘到 `records/`。

整体说明和界面操作步骤见[根目录 README](../README.md)。

## 功能

- **批量账号**：每行一个账号，支持 `账号,密码`、制表符、`----`、空格分隔；`#` 和 `//` 开头为注释；自动去重，格式问题行逐条记入日志。
- **导入文件**：系统文件对话框选择 `.txt` / `.csv` / `.tsv`，追加到账号框。
- **并发控制**：并发数 1–8（默认 2），暂存间隔 0–2 秒（默认 0.25 秒，逐题 `CacheTheoryPractice` 之间）。
- **仅取卷校验**：勾选后只登录、取卷、校验答案键并保存试卷记录，不暂存、不交卷。
- **实时结果表**：账号、状态、姓名/学校、试卷号、暂存进度、得分、说明逐格刷新；状态按成功/警告/失败着色。
- **运行日志**：自动跟随末尾的滚动日志，记录登录成功、取卷、校验、暂存里程碑、交卷、失败与结束汇总。
- **停止 / 重试 / 导出**：可中途取消（未开始的账号标记为已取消）；可只重试失败账号；可导出带 BOM 的 CSV 与不含密码的 JSON 汇总。
- **记录文件**：每个账号保存 `paper_<账号>_<时间>.json` 与 `result_<账号>_<时间>.json`；批量导出保存 `batch_<时间>.csv` / `.json`。

## 运行与构建

需要 Go 1.27.3+。先把 MyGo 源码克隆到仓库根目录的 `mygo/`（`go.mod` 的 `replace` 指向它）：

```sh
# 在仓库根目录执行
git clone https://github.com/egoist/mygo mygo
```

然后：

```sh
cd jijiu-batch
go run .                              # 直接启动原生 UI 窗口
go test ./...                         # 协议 / 批量 / 解析 / 校验 / 界面测试（无需真实平台）
go build -o build/jijiu-batch.exe .   # 单文件可执行程序
go tool mygo build                    # 用 MyGo CLI 打包（读取 mygo.json 与 resources/icon.png）
```

`records/` 默认落在可执行文件旁；`go run` 时可执行文件在临时构建目录，会自动改用当前目录下的 `records/`。
也可用环境变量 `JIJIU_RECORDS_DIR` 指定记录与导出目录。

## 账号文件格式

```text
# 每行一个账号
13800000000,password
13800000001	password
13800000002----password
13800000003 password
// 也支持中文逗号
13800000004，password
```

## 批量流程

单个账号（`internal/jijiu/batch.go` 的 `RunAccount`）：

1. `GET /MobileHome/testOnline` 预热会话；
2. `POST /ApiTheory/UserCheckLogin`（账号密码经 AES-128-ECB + Base64 加密，密钥来自平台前端 `base.js`）；
3. `GET /ApiTheory/VerifyDailyAnswerNumber`，非 `yes` 记为「跳过：今日答题次数已用完」；
4. `GET /ApiTheory/getTheoryPractice`，保存原始试卷 JSON，调用 `ValidatePaper` 校验答案键；
5. 若启用交卷：逐题 `POST /ApiTheory/CacheTheoryPractice`（间隔可配），再
   `POST /ApiTheory/TheoryPracticeSubmit` 提交 JSON，保存原始回执并解析得分 / 正确 / 错误数；
6. 任一阶段返回 `code=407` 即判定登录过期并终止该账号；其余业务码 / 非 JSON 响应都带上阶段与平台 `msg`。

批量（`RunBatch`）：信号量限制并发，结果按输入顺序返回；`cb(idx, update)` 可能来自多个 goroutine，界面层统一经 `ui.Context.Post` 回到主线程更新信号。

## 项目结构

```text
main.go                 应用入口（MyGo 原生 UI 窗口）
app.go                  状态信号、批量调度、行更新、日志、重试、导出、导入
view.go                 界面布局与表格列
main_test.go            ui.NewTester 无窗口界面测试（确认/批量/仅取卷/重试/空输入）
internal/jijiu/
  crypto.go             登录密码加密（AES-128-ECB + PKCS#7 + Base64）
  parse.go              账号文本解析
  paper.go              试卷结构、答案键校验、FlexID（数字/字符串 ID 兼容）
  client.go             HTTP 会话、接口封装、异常与业务码处理
  batch.go              RunAccount / RunBatch / 阶段与事件
  records.go            记录落盘、CSV / JSON 导出
  *_test.go             httptest 假平台：协议全流程、失败分支、并发上限、取消、导出

mygo.json               应用打包配置
resources/icon.png      应用图标
```

## 测试

```sh
go test ./...
```

- `internal/jijiu` 用 `httptest` 假平台解密登录表单、校验 Cookie 会话、统计并发在途请求数，覆盖：
  AES 测试向量、账号解析、答案键异常分支、完整交卷流程、仅取卷、错密码 / 次数用完 / 答案键异常 / 407、
  并发上限与结果顺序、取消语义、CSV/JSON 导出（确认不泄漏密码）。
- 根包用 `ui.NewTester` 跑通界面：解析计数、确认/取消、批量完成后的表格与日志、仅取卷参数、
  重试失败、空输入提示，并检查无未跟踪读取 / 静态副作用。

## 已知说明

- 平台证书不在系统信任链中，HTTP 客户端按旧版行为关闭了证书校验（`InsecureSkipVerify`）。
- 登录沿用理论自测账号接口 `/ApiTheory/UserCheckLogin`，不涉及管理员验证码登录流程。
- 「重试失败」会以失败账号重新开始一批，表格与导出内容对应这一批。
- 平台若调整响应字段（如 `TrueAnswer`、`otherdata`、交卷 `data` 结构），需同步修改 `internal/jijiu/paper.go` 与 `client.go`。
