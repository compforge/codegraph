# 语言案例

每个案例用一组源码和一份 `case.toml` 说明 CodeGraph 应该产生的结果。案例通过公共 API 构图，
使用默认 `Options`。Go 依赖已就绪后可以离线运行，无需安装示例项目的依赖、启动解释器或下载真实仓库。

## 运行

从仓库根目录执行。`CASE` 匹配完整目录段，两个条件同时提供时取交集。没有匹配项会失败。

```sh
make test-cases
make test-cases LANGUAGE=python
make test-cases CASE=go/calls
make test-cases CASE=go/calls/method-values
```

语言案例默认开启[阶段验证](../../docs/pass.md#阶段验证与调试)。调试单个案例时，`CASE_TRACE=1` 输出各 Pass 的耗时和工作量增量，
`DUMP_AFTER` 选择阶段，`DUMP_PATH` 可选填案例内的源文件路径。例如，下面的命令可以看到 `q.Send()` 通过接收者类型解析到 `Queue.Send`，
而 `copy()` 通过可调用值绑定指向同一方法。

```sh
make test-cases CASE=go/calls/method-values CASE_TRACE=1 DUMP_AFTER="call resolution" DUMP_PATH=app/use.go
```

常规 `go test ./...` 也会运行这些案例。需要对照编译器时，首次执行 `make setup-typescript-corpus`，
再运行 `make test-case-oracles`。它复用四种语言的 `imports/alias-shadowing` 项目，
另外检查独立参照和六种提交顺序与并发组合。结果写入 `.case-results/`，可用 `CASE_REPORT_DIR` 指定其他位置。

需要控制构建顺序、补料、预算或分析级别时，使用
[公共 API 测试](../semantics/)。真实项目和独立参照见[仓库评测](../../docs/corpus.md)。

## 添加案例

1. 在 `testdata/<language>/<feature>/<case>/` 建目录。语言使用 `go`、`python`、`javascript` 或 `typescript`，TSX 放在 `typescript` 下。
2. 写能复现行为的最小源码项目。除根目录的 `case.toml` 外，所有普通文件都以相对路径送入 `Build`，包括 `go.mod` 等清单。保留语法错误用例的原始内容，避免加入生成物和缓存。
3. 写明 `description` 和至少一项断言。用 `make test-cases CASE=…` 验证。目录自动发现，未知字段会报错。

例如，[Python 多继承](testdata/python/calls/multiple-bases/)要求调用保留两个独立来源。

```toml
description = "Keep both declarations from independent bases"
diagnostics = []

[[relations]]
source = "main.py#Child.entry"
kind = "calls"
expression = "self.run()"
targets = ["main.py#A.run", "main.py#B.run"]
basis = "inherited_method"
confidence = "constrained"
```

## 断言范围

- `[[symbols]]` 的 `name` 使用 `文件相对路径#限定名`，`kind` 使用公共节点类型，如 `Method`。所有符号引用必须唯一定位一份声明。同名声明可用名称所在的行号区分，例如[方法重载](testdata/typescript/calls/method-overloads/)中的 `api/store.ts:4#Store.add`。
- `[[relations]]` 用 `source` 和 `kind` 选定一个来源声明的一种直接依赖，如 `calls` 或 `reads`。列全该组的所有表达式及各自的目标。遗漏、重复、多余目标都会失败。其他组不受约束。
- `expression` 按关系位置对应的源码原文匹配。调用包含实参列表，属性读取通常只写属性名。同组内用不同表达式区分位置，重复的相同写法可拆到不同函数。`targets = []` 断言此处没有目标，见 [implements](testdata/typescript/calls/implements/)。
- 可选的 `basis` 要求每条命中关系恰有一条对应依据，`confidence` 检查关系的置信度。见 [Go 方法值](testdata/go/calls/method-values/)。
- 顶层 `diagnostics` 列出完整诊断代码，顺序无关，保留重复次数。空数组要求没有诊断，省略则不检查。见[循环继承](testdata/typescript/diagnostics/cyclic-inheritance/)。
- `[[documents]]` 和 `[[directories]]` 通过 `source`、`target` 路径检查有向 `depends_on`。`absent = true` 要求两端存在且没有这条边。见 [JavaScript 重导出](testdata/javascript/imports/reexport/)。

每个案例还会自动检查能定位到两端源码的直接依赖。跨文件时，文件依赖必须包含原始关系 ID；
跨目录时，两端文件所在的直接父目录也必须保留该 ID。同一文件或同一目录内的使用不能产生对应层的自依赖。
