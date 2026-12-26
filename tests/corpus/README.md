# 真实仓库评测

每个 [project.toml](projects/go/go-stdx/project.toml) 固定一份源码。项目目录名是 `CORPUS` 选择器和报告目录名，父目录指定语言。

| 目录 | 职责 |
|---|---|
| [projects/](projects/) | 仓库、完整提交、归档摘要和分析范围 |
| [oracle/](oracle/) | Go 编译器、CPython 和 TypeScript Compiler API 提供的独立参照 |
| [evaluation/](evaluation/) | 输入校验、公共 API 观测、评分、基线对比与报告 |
| [history/](history/) | 已发布版本的评测记录 |

## 运行

在仓库根目录执行。首次运行 TypeScript 参照先安装锁定的编译器依赖。

```sh
make setup-typescript-corpus
make test-corpus CORPUS=go-stdx,repokit
make test-python-corpus
make test-typescript-corpus
make eval
```

`make eval` 与 `make test-corpus` 使用相同的真实项目入口。默认写入 `.corpus-results/`。
`repokit` 对应原来的 `repocli` 项目，保留原固定提交。目录调整后评测器摘要已变化，基线比较需要同一评测器和输入身份。
详见[指标口径和回归门禁](../../docs/corpus.md)。

手写源码统一放在 [Cases](../cases/README.md)。`make test-cases` 快速检查声明和依赖，
`make test-case-oracles` 另行复用四组案例核对编译器答案与增量构建结果。

## 添加项目

1. 在 `projects/<language>/<name>/` 写 `project.toml`。项目名在各语言之间唯一，保留 `all` 和逗号给选择器使用。
2. 填入 GitHub 仓库地址、完整 commit 和下载归档的 `archiveSHA256`。归档缓存在本机，校验通过后才解包。
3. Go 使用根模块的生产包。Python 填写 `sourceRoot` 并提供人工核对的 [bindings.json](projects/python/agentue/bindings.json)。
   TypeScript 用 [profile.json](projects/typescript/doctor/profile.json) 指定 tsconfig、源码根和工作区。
4. 运行 `make test-corpus CORPUS=<name>`。对照源码和独立参照核实差异，将可复现的问题缩减为最小语言案例。
