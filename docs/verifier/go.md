# Go 真实仓库评测

[统一评测](corpus.md)按源码位置和目标比对依赖。下文说明 Go 的包加载范围和编译器参照。

## Go 语料与参照

[Go 项目目录](../../tests/corpus/projects/go/) 下的 `project.toml` 分别固定 go-stdx、agentgo、repokit 的完整 commit 和源码压缩包 SHA-256。
原 `repocli` 项目使用仓库现名 `repokit` 选择和保存报告，固定提交与归档摘要保持不变。
下载内容必须通过校验；缓存只保存压缩包，每次运行解压到独立临时目录。源码保留原始许可证。
依赖解析使用原仓库的 go.mod/go.sum 与只读 module 模式，不使用本机 go.work。

当前 profile 选择根 Go module 在 **linux/amd64、CGO_ENABLED=0** 下的非测试包，包括可编译的
examples。所有 `.go` 文件都进入输入清单，记录摘要及纳入/排除状态；测试文件、平台不匹配文件、
testdata、嵌套 module 等不混入已评估分母。此 profile 不代表所有平台和构建标签。

参照使用官方 `go/packages` 加载源码和类型信息，再独立收集 `go/ast` 声明、调用表达式、import，
以及 `go/types` 的定义和使用绑定。生产适配器和参照侧都使用 Go AST 和 `go/types`。
参照侧独立加载包和核对目标，不调用 CodeGraph 内部提取和绑定逻辑。

参照加载或类型检查失败会保留 error 报告并使命令失败，不把残缺参照当成完整空答案。
参照目标使用源码路径与标识符字节位置，比较时不依赖 CodeGraph 生成的 ID。

[标识符绑定观测](../../tests/verifier/evaluation/semantic_projection_test.go)保留完整调用，再对照名称位置。
普通直接调用可同时证明名称绑定。经函数别名调用时，`calls` 指向函数，`reads` 指向别名。
当全部证据来自 `callable_binding` 或 `callable_argument` 时，评测不把调用目标再投影为名称引用。
例如 `cfg.Load()` 中的 `Load` 引用字段，实参提供的函数只计入调用目标。有独立直接绑定证据时仍按名称位置计分。

## Go 评分口径

| 测量 | 分母和比较内容 |
|---|---|
| declarations/all | 非空白、非 import 别名和标签的源码定义；包含参数、短变量声明等图契约外绑定 |
| declarations/contract/* | 当前声明契约内的函数、函数字面量、类型、显式单名称 var/const、命名类型成员；比较名称、类别与完整范围 |
| reference_facts | 类型检查器识别的标识符使用位置；内建名称及包限定符单列排除 |
| call_expressions | AST 调用表达式位置；分别报告普通调用、动态调用、内建函数与类型转换 |
| import_facts | import 路径与源码发生位置 |
| references/calls target hits | 可静态确定且目标为已纳入图声明类别的内部使用位置，正确目标出现在图边中即命中 |

Go 函数字面量由参照侧的 `ast.FuncLit` 确定范围，用 `func` 关键字定位。两个闭包即使调用相同目标，
各自的调用关系也必须匹配对应的闭包声明和调用位置。仅命中目标不足以证明调用者正确。
