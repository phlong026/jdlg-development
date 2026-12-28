# 逐页方案册接续与 PDF 原件复核

本次主线集成包含服务端、手工建表脚本和离线回放工具。小程序仍沿用主线原有入口，未加入旧开发分支的独立页面、付费重绘或供应商切换。主线原有的文档生成、历史资料、预览和下载校验继续生效。

## 启用条件和回退

1. 在隔离环境先验证 MySQL 8 的两份手工迁移。[版本回执](../service/sql/agent_page_book_editions_v1_up.sql)保存发布版本与私有对象的对应关系，[工作区](../service/sql/agent_page_book_workspaces_v1_up.sql)保存恢复进度。服务启动时只读检查表、列、InnoDB 和唯一索引。缺少必要条件时不注册逐页接口，也不启动旧稿扫描。
2. 保留普通方案册的 `AGENT_PROPOSAL_PYTHON`、`AGENT_PROPOSAL_SCRIPT`、`AGENT_PROPOSAL_PDFTOPPM`、`AGENT_PROPOSAL_FONT_DIR` 和 `AGENT_PROPOSAL_ASSET_ROOT`。将 [page_book.py](../service/designproposalpdf/page_book.py) 和同版本渲染模块放在 [render.py](../service/designproposalpdf/render.py) 旁。验证 Pillow、ReportLab、pypdf、Poppler 及中文字体和字符映射。字体或图像缺失导致检查失败时不得发布空白页。
3. `AGENT_PAGE_BOOK_ROOT` 可指定私有绝对路径，缺省使用原素材根目录。子目录 `agent-page-books-v1` 必须为服务账号私有，不可指向静态站点。保留至少 1 GiB 可用空间。确认 COS 私有读写可用，并分别检查两台节点的任务归属和进度代次。
4. 所有节点默认只扫描迁移，不开放逐页路由和任务入口。先停止旧版本的逐页写入，列出每台旧节点的私有目录并留存只读备份。逐个比对本地任务、用户、会话、版本、修改正文和远端工作区代次，核实已迁入或按原发布回执归档。遇到来源变化、进度分叉、读取失败或遗漏时，保留现场并暂停切换。没有旧稿的全新环境也须确认目录及账号配置正确。
5. 完成全部节点核对后才能在提供服务的节点配置 `AGENT_PAGE_BOOK_MIGRATION_COMPLETE=1` 并重启。该标志由运维确认，不会由某一节点自行推断其他节点已经扫描完成。未配置或其他值均不开放。否则新节点第一次读取可能先创建空白大纲，阻止旧节点的编辑同步。原有普通成册不受此开关影响。
6. 需要回退时，先停止所有节点的逐页写入并保留工作目录、原件和数据库备份。回退程序时保留两张表。若必须清除空表，再按[工作区](../service/sql/agent_page_book_workspaces_v1_down.sql)、[版本回执](../service/sql/agent_page_book_editions_v1_down.sql)的顺序执行。任何有效记录都会阻止删表。遇错继续的客户端可能返回成功退出码，仍须核对数据库错误与保留记录。不要为通过回滚检查而清空记录。

## 请求与状态

[路由](../service/route/agent_page_book.go)位于 `/api/v1/miniprogram/agent/runs/:task_no/page-book`，沿用登录、签名和禁止缓存策略。仅访问自己在有效或已归档会话中的任务。普通出册与逐页出册使用独立的工具副本。逐页版核对源图与几何绑定，不能用预览图顶替原图。

| 请求 | 业务约束 |
| --- | --- |
| GET | 读取大纲和当前进度。任务资料必须与所属用户、会话和运行记录匹配。 |
| POST | 签署实际 JSON 请求体。发送 `action` 和当前 `revision`。遇到 409 应刷新确认内容，禁止自动重放写操作。 |
| GET `/pages/:page?version=N` | 只读取通过检查、版本相符的单页 PNG。 |
| GET `/pdf?revision=N` | 只下载对应修订的完整 PDF。读取私有对象前后均核对可用账号和企业微信验证资格。 |

[状态转换](../service/agent/page_book.go)要求从大纲开始。运行中可以暂停，暂停或失败后可以继续。锁页必须已通过检查，锁定后要先解锁才能修改。修改须指定页码、章节序号和有效正文。运行中不接受编辑。重试只处理指定页。全部页面通过才允许合并，归档版只读。

[共享工作区](../service/model/agent_page_book_workspace.go)在专用 MySQL 连接上持有任务锁，使用代次校验阻止旧节点覆盖新进度。每个新对象必须回读并核对摘要后才允许更新进度。失去连接或无法确认提交结果时，重新读取共享进度并核对所属任务。不要假定写入失败。

## 本地验证

- 用隔离 MySQL 执行 [Agent 工作流](../.github/workflows/agent-quality.yml)中的迁移、恢复、归属、签名及竞态检查。发布记录与工作区都应覆盖空表、缺表、重入和非空回滚。
- 在 `service/designproposalpdf` 执行 `python3 -B -m unittest discover -v`，覆盖缺页、错误引用、单像素差异、错图、文字遮挡、回执与目录互相覆盖等反例。
- 在 `service` 执行 `go test -count=1 -v ./agent -run '^TestFullBatchMySQLFourFloorReplay$'`。使用隔离的 `AGENT_MYSQL_TEST_DSN`、私有 `JDLG_REPLAY_FIXTURE`、独立的 `JDLG_REPLAY_OUTPUT`、原始 `JDLG_GEOMETRY_ORIGINAL` 和 `JDLG_REPLAY_FONTS`。同时开启 `JDLG_GEOMETRY_REPLAY=1` 和下述逐房、逐页及归档选项。两个子测试必须实际通过。分别检查 27 份素材、23 个房间、30 张预览、30 份单页、27 个链接和整册。输入为获授权的离线样例，模型和出图响应来自冻结记录，不代表供应商实机生成。

## 四层离线回放的原件保管

完整回放启用 `JDLG_ROOM_REPLAY=1`、`JDLG_REPLAY_PAGE_BOOK=1` 时，可再把 `JDLG_REPLAY_PAGE_ARCHIVE` 设为本次新建的私有绝对路径。目录权限设为 0700，不得是符号链接，不能与回放素材、输出、单页临时工作区重叠。未设置时仍按原约定运行。此选项只供获授权的离线回放使用，原件不可放在代码库、公开链接或客户交付目录。

[回放测试](../service/agent/room_replay_mysql_test.go)在全部 30 页验收和整册回读后，临时目录清理前同步调用[归档工具](../service/designproposalpdf/page_archive.py)。连续和续跑分别写入 `continuous` 与 `resume`，各自包含 `archive/`、`booklet.json` 和 `archive.json`。归档路径被占用、模式错误、回执或合并件不符均令测试失败。失败后保留现场，改用新的私有目录重跑。

复核时，用外部独立保管的两个模式的 `archive.json` 和 `booklet.json`，先核对其验收清单 SHA-256，再读取各自的 `manifest_sha256` 作为 `PIN`。`MODE` 指向相应模式的私有目录，`PROOF` 指向独立保管处。对每个模式分别执行下列命令，检查输出与原始证明一致。

```sh
python3 -B service/designproposalpdf/page_archive.py --archive "$MODE/archive" --reference "$PROOF/booklet.json" --verify-pin "$PIN"
```

归档验证包括输入、素材、每页 PDF 和预览图、整册及重装结果。旧原件缺失时保留未通过记录，不用同图重绘、替换摘要或重算验收清单的方式消除失败。

## 旧节点首扫与跨节点接续

启动后的第一次后台扫描会寻找本机旧稿。此前若文件锁被短暂占用或读取工作区时连接中断，只要用户没有再次访问原节点，可能要等下一次每日扫描。现在对进入导入前的暂时错误最多检查五次，间隔 10、20、40、80 毫秒，保留原有总超时和取消机制。每次等待前释放两把锁，重试时重新取得工作锁和日志锁，重新读取旧稿并核对所属用户、任务、目录及共享版本。文件锁冲突和坏连接的判断参见 [flock 文档](https://man7.org/linux/man-pages/man2/flock.2.html) 与 [Go 数据库驱动契约](https://pkg.go.dev/database/sql/driver#ErrBadConn)。

[导入核验](../service/agent/page_book_adoption.go)比对当前任务来源与原始摘要，重建大纲，只允许与页面同步的有效正文编辑。尚未准备素材时比对服务端任务，已经准备时在独立临时目录重取素材并逐一核对文件和摘要。后台首扫和首次访问共用相同校验，写入前失败不会把本地文件升级为共享进度。原有单页和合并检查继续执行。会话有了更新的任务或图文、审核版本不匹配时，保留旧稿，禁止借用新任务资料继续旧版排版。已发布文件仍按原有回执和授权读取。

已共享、已归档、绑定无效、无权访问或已有远程进度时均不迁入。进入实际导入后不会因连接中断重放写操作。未成功时保留本机目录，切换节点前仍要核对实际的远程代次。根目录不可读、文件持续被占用或数据库持续不可用时，短暂重试不能保证首扫成功。

[原先的跨节点用例](../service/agent/page_book_workspace_mysql_test.go)仍保持原来的 100 次轮询及每次 10 毫秒间隔。[新增故障注入](../service/agent/nine_adopt_mysql_test.go)另查短暂排他锁、坏连接、永久拒绝、取消、重试上限和新旧代次的保护。
