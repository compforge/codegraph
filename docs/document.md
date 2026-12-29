# Document 材料契约

## 定位与身份

Document 是调用方提供的一份快照材料，由逻辑路径及文件内容、symlink 目标路径或 gitlink 固定 commit 组成。
它可以来自文件系统、Git revision 或内存；材料获取、仓库发现与依赖枚举由调用方负责。
CodeGraph 只分析显式提供的材料，使相同输入的结果不受本机 checkout 状态影响。

路径使用快照相对、斜杠分隔的逻辑名称，满足 fs.ValidPath，不是绝对路径或 URL。
路径不必在磁盘存在，用于材料身份、语言识别、相对导入上下文及源码位置。
快照身份由 Graph 持有。图中按路径找到文档，缓存还需要判断这份文档的材料是否相同。

| 接口 | 依据 | 使用范围 |
|---|---|---|
| `Document.ID()` | 逻辑路径 | 定位对应的 Document 节点，同一路径在不同快照中可有不同内容 |
| `Document.Key()`、`Facts.Key()` | `MaterialKey{Path, Digest}` | 复用单文档提取结果。路径参与语言识别、相对引用和源码定位 |
| `Facts.Digest()` | 材料种类和原始内容、符号链接目标或 gitlink 提交 | 比较与路径无关的材料摘要 |

例如重命名 `a.ts` 为 `b.ts` 后，未修改的源码仍有相同的 Digest，图 ID 和材料 Key 都会变化。
同一路径修改源码后，图 ID 保持稳定，材料 Key 改变。`Document.Key()` 读取当前材料，
`Facts.Key()` 从提取时保留的原始事实计算，修改公开的查看字段不影响结果。零值 `Facts` 返回零值 Key。
[结构化身份与图 ID](resource.md#结构化身份与图-id)说明编译和发布阶段各自的身份范围。

## 材料类别与语法格式

Document、Directory 在图中分别使用 `Document`、`Directory` NodeKind，联系由 RelationKind 表达。
物料分类统一保存于 Tags。[图投影](backend/graph.md) 的 DocumentKind 和 DirectoryKind 只描述视图节点。Language 记录语言适配器名称，Gitlink
保存调用方提供的子模块 commit，Symlink 保存原始目标路径。两种链接分别带 gitlink / symlink 标签，
跳过格式分类和语法解析，不因路径类似源码而带 source 标签；直接路径角色标签仍然累加。

Document 的标签由格式分类和路径规则累加：已识别代码格式带 source，Markdown/RST 带 documentation，
已识别数据、清单、样式及图片等资源格式带 resource。格式和直接路径规则都没有标签时，Document 使用 UnknownTag（unknown）；分类不依赖解析成功。
常见二进制格式带 binary，压缩包和归档同时带 archive 和 binary。PNG 同时带 resource 和 binary，SVG 只带 resource。
分类结合扩展名和前 512 字节中的格式签名或 NUL 字节，能识别无扩展名的 ELF、Mach-O 等文件。
文件大小、可执行权限和所在目录不能单独证明二进制格式。调用方通过 AdmissionPolicy.ExcludedTags 选择排除哪些材料。
manifest、generated、dependency、tooling 等角色通过可配置路径规则追加，同一材料可以有多个标签。
Directory 没有文件格式分类，仅应用路径规则，也不追加 unknown 兜底。祖先标签不复制到子节点，但准入检查会检查祖先目录。

输入 Document 与图中的 DocumentNode 职责不同：前者提供材料，后者组合 Node，作为同一图节点的
类型化查询结果。`g.Document(path)`、`g.Node(DocumentID(path))` 和 Cypher 读取相同事实，
返回值均可独立修改；DocumentNode 不另存成员或 outline。

## Directory 与路径标签

Builder 根据已接纳 Document 的路径补齐祖先 Directory，包括根目录 `.`，同一路径只创建一个节点。
Directory 的 Path 是快照相对路径，不带末尾斜杠；其身份为 `DirectoryID(path)`。
`g.Directory(path)` 返回同一图节点的类型化视图。目录存在只证明它是已提供材料的祖先，
不证明内容完整，也不触发文件系统扫描。没有输入材料时不生成目录；gitlink 自身仍是 Document。

可定位的 Symbol 通过 [`located_in`](backend/kinds.md#物理归属) 指向源码 Document，
Document 和子 Directory 通过同一关系指向直接父 Directory。
语言 Package、Module 等节点由适配器组织，namespace 查询继续使用语义关系。
Directory 不具有源码 Location，其路径可通过 Node.Path 或 Cypher 的 path 属性查询。

`Tag` 是以 string 为底层类型的开放枚举，内置 UnknownTag、ManifestTag、LockfileTag、VersionTag、GeneratedTag、TestFixtureTag、
TestTag、DependencyTag、BuildOutputTag、CacheTag、MinifiedTag、ToolingTag、ConfigTag，以及 SourceTag、DocumentationTag、ResourceTag、BinaryTag、ArchiveTag、SymlinkTag、GitlinkTag，也允许调用方定义新值。
CodeGraph 负责执行分类规则并在节点上保存标签；如何分类、标签在业务中意味着什么，以及如何处理已标记材料，由调用方决定。
`TagRule{Name, Pattern, Languages}` 按规范化路径应用 Go 正则；规则可以匹配 Document 和 Directory。
可选 `Languages` 以现有 `Language(path)` 返回的适配器名称限制匹配，空列表不限制；它只识别路径，不加载 parser。
内置 `BuiltinTagRules()` 是可替换的默认策略，覆盖清单、常见生成文件、测试素材、依赖、构建输出、缓存、压缩资源、仓库配置及开发工具材料。

Directory 和 Document 共享四种信号。Confirm 表示证据足以确认，Veto 表示证据足以排除。
Support 和 Oppose 分别提供支持与反对的依据，具体组合由每个 tag 的 Resolve 决定。硬证据冲突或依据不足时返回 unknown。
只有 yes 加入直接标签。Kind 只限定规则的适用对象。普通路径规则命中即确认，Decision 可以查询依据。
目录过滤读取祖先自己的标签，Document 自身保留直接分类。

规则通过 TagMaterial.Lookup 查询调用方提供的稳定快照路径信息。Build 自动索引本批 Document 的路径，
增量 Builder 可通过 Options.TagLookup 提供整个快照的视图。目录名 target 单独只能提供支持信号。
相邻 Cargo 或 Maven 清单及其对应产物布局可以共同确认 build_output。缺失的快照材料不产生反对信号。

`GeneratedTag`（`generated`）使用明确的生成产物命名约定：

| 范围 | 内置路径规则 |
| --- | --- |
| 通用 | `*.generated.*`、`kitex_gen/` 目录及其后代 |
| Go | `*.gen.go`、`*.pb.go`（包含 `*_grpc.pb.go`）、`*.pb.gw.go` |
| Python | `*_pb2.py`、`*_pb2.pyi`、`*_pb2_grpc.py`、`*_pb2_grpc.pyi` |
| C / C++ | `*.pb-c.c`、`*.pb-c.h`、`*.pb.cc`、`*.pb.h`（包含 `*.grpc.pb.cc/h`） |
| JavaScript / TypeScript / CSS | `*.js.map`、`*.jsx.map`、`*.mjs.map`、`*.cjs.map`、`*.css.map`、`*.d.ts.map`、`*.d.mts.map`、`*.d.cts.map` |

规则只检查路径，无需调用语言适配器或读取文件头；它表达命名约定，不证明文件由某次构建产生。
普通 `.js`、`.d.ts`、`.pyi` 和含义不明的 `.map` 不因此自动带 generated 标签；其他语言或生成器可追加 TagRule。
例如 `devloop/dist/hooks/runtime.js.map` 带 `build_output` 和 `generated`；生成源码可以同时带 `source`。
标签本身不排除材料；显式使用 `AnalysisAdmission()` 时，其已有 generated 排除策略会覆盖这些新增匹配。
文件头中的生成声明不在路径规则的识别范围内。

其中 `ToolingTag`（`tooling`）匹配 `.git`、`.idea`、`.vscode`、`.codebase`、`.devloop`、`.codex`、
`.claude`、`.agents`、`.cursor` 路径段，包含嵌套目录及其后代材料。
`AGENTS.md`、`CLAUDE.md`、`GEMINI.md` 在任意目录下带 tooling 标签，并保留 Markdown 的 documentation 标签。
`ConfigTag`（`config`）覆盖 `.dockerignore`、`.gitignore`、`.ignore`、`.gitattributes`、`.editorconfig`、
`.env`、`.env.*` 和 `tsconfig.json`。配置标签描述文件角色。TypeScript 适配器还使用
`tsconfig.json` 中的静态输出配置参与[模块绑定](frontend/javascript.md#模块绑定)，不会建立项目身份。
`ManifestTag`（`manifest`）覆盖 `go.mod`、`go.work`、`pyproject.toml` 和 `package.json`。
`go.work` 在这里仅按路径标注为 workspace 清单，不因此解析 `use` / `replace` 或加载本地模块。
`LockfileTag`（`lockfile`）标注依赖解析结果：`go.sum` / `go.work.sum`、`uv.lock` / `poetry.lock` /
`Pipfile.lock` / `pdm.lock` / `pylock.toml` / `pylock.<name>.toml`、Node 包管理器锁文件、
`Cargo.lock`、`Gemfile.lock` 和 `composer.lock`。规则匹配完整文件名，不将任意 `.lock` 文件视为依赖锁文件；
锁文件不自动带 manifest 标签，也不改变解析或准入策略。
`VersionTag`（`version`）匹配任意目录下完整文件名 `VERSION`，不匹配 `VERSION.txt` 或 `MY_VERSION`。
它描述版本标记文件的角色，不解析或验证版本内容，也不意味着该文件没有构建依赖。
Markdown 已按格式带 documentation 标签，包括普通 `.md` 文件；读取完整材料分类应使用
`DocumentTags`，仅调用 `Match` 只能取得路径规则标签。
`TestTag`（`test`）表达测试文件的命名约定：Go 的 `*_test.go`、Python 的 `test_*.py` / `*_test.py`，
以及 JavaScript / TypeScript 的 `*.test.*`、`*.spec.*` 和 `__tests__/` 下的源码文件。
ECMAScript 使用同一 `Language(path)` 识别结果，包括 `.mts` / `.cts` 和上游别名，不另维护一份后缀白名单。
它不证明文件可执行或测试一定会运行；测试发现、推荐和执行仍由消费者决定。
`conftest.py` 等支持文件及普通 `tests/` 下的 helper 不自动带 test 标签；`test_fixture` 独立描述素材目录，
可与 test、source、dependency 等标签叠加。默认路径规则可禁用或替换，图节点与独立 matcher 保持一致。
nil TagRules 选择内置规则，显式空集合关闭路径标签，非空集合替换内置路径规则；格式标签仍保留。追加方式如下：

```go
rules := append(codegraph.BuiltinTagRules(), codegraph.TagRule{
    Name:    codegraph.Tag("test_support"),
    Pattern: `(^|/)tests?(/|$)`,
})
builder, err := codegraph.NewBuilder("revision", codegraph.Options{TagRules: rules})
```

只需要路径分类时，可以独立创建匹配器，无需提供 Document 或构图：

```go
matcher, err := codegraph.NewTagMatcher(rules)
if err != nil {
    return err
}
tags := matcher.Match("tests/input.pb.go")
```

`NewTagMatcher` 校验并编译规则，nil、空集合和替换规则的含义与 Builder 一致。
匹配器创建后固定，可以并发复用；调用方后续修改规则或返回的标签不会影响它。
`Match` 接收规范化的快照相对路径，使用 `/` 分隔、目录无末尾斜杠、根目录为 `.`。
`DocumentTags(Document)` 在直接路径匹配上补入材料或格式标签。只传路径时仅使用路径证据；
单独分类可传入文件头，Observe 也只会看到所给字节。提交构图时仍需提供完整内容。
若最终标签为空则返回 `[unknown]`；gitlink / symlink 自带材料标签，不使用 unknown 兜底。
禁用路径规则和零值 matcher 仍保留材料、格式标签及 unknown 兜底。
一旦格式或路径规则提供标签，就不自动追加 unknown。它只表示当前分类未识别，不表示解析失败或影响分析不完整。
`ExcludedBy(Document, excludedTags)` 检查材料标签及每一级祖先目录，返回命中的排除标签。
Builder 与消费者在材料预算之前共用这两个入口；Directory 节点使用 `Match`。

所有匹配结果累加，同名标签去重并按名称排序；
规则顺序不影响结果。正则默认允许部分匹配，完整匹配需要显式添加 `^` 和 `$`。
路径标签只来自自身路径匹配，不继承祖先标签。例如 `^vendor$` 只标记 vendor 目录，
`(^|/)vendor(/|$)` 则分别匹配目录与其后代材料。

标签分类不进入原始提取缓存；标签自身不控制 parser 或材料排除。
显式设置 `Options.Admission` 后，Builder 在解析前消费标签进行准入，见 [分析材料与图准入](admission.md)。
同一份 Facts 可以在不同 Builder 中使用不同标签规则；未知格式和解析失败的 Document 仍保留路径标签。
是否根据 dependency 或 generated 跳过评审由消费者决定。

```cypher
MATCH (d:Document)-[:located_in]->(p:Directory)
WHERE 'generated' IN d.tags
RETURN d.path, d.tags, p.path
```

## Symlink 材料与关系

`Document{Path: "filea", Symlink: "file2"}` 表达普通文件软链接。Symlink 保存调用方提供的原始
斜杠分隔目标，不要求目标已提供；相对路径以链接的父目录为基准。Content、Gitlink、Symlink
互斥；空 Symlink 表示普通文件，链接目标不允许 NUL。链接自身不能使用根路径 `.`。
链接 payload 参与缓存身份及材料字节预算；同一快照不得改变同一路径的材料类别或目标。

链接仍是独立 Document，可通过 `g.Document`、Node JSON 的 `symlink` 和 Cypher `d.symlink`
读取。它不复制目标的内容、符号、语言或标签，不触发磁盘读取。链接路径不能同时接纳后代材料；
目录链接的目标材料应以实际目标路径提交。

当目标是已接纳的 Document 或其已知祖先 Directory 时，图发布
`(link:Document)-[:links_to]->(target)`，证据为 exact / symlink_target。
它表达直接条目引用，与源码名称绑定的 aliases 分开；`a → b → c` 保留两条关系，
直接自引用及环也如实保留，不表示解引用成功。目标为 gitlink 时只连接该不透明条目，不穿透子仓库。
LinksTo 不属于源码语义的 IsDependency 集合，材料依赖消费者显式选择该关系及遍历策略。

目标路径按已知目录逐段验证后处理 `..`，不先用词法清理跨越文件、缺失目录或链接。
绝对路径、逃逸快照、缺失目标，以及需要穿过 symlink / gitlink 条目的路径，保留原始目标并报告
`unresolved_symlink`，不虚构目标节点。这是快照内直接引用解析，不实现目录别名展开或宿主文件系统的
解引用规则。目录节点只证明是已提供材料的祖先，不代表完整目录清单。

补充目标材料后重建会补齐关系并移除已解决的诊断，之前发布的 Graph 不变。准入决定材料与端点
是否发布，关系遵守两端均存在的约束及关系/证据预算。链接分类本身不保证消费者的验证复用安全；
读取 Git mode / readlink、捕获目标、计算依赖闭包和选择执行策略仍由 RepoKit 等调用方负责。

## Manifest 材料

调用方以带有 `Path` 和 `Content` 的 `Document` 提交清单，和源码共用快照、路径及冲突规则。
文件中的显式声明可随 Document 发布。用于解析导入的入口和输出布局由本轮编译消费。
例如 `package.json` 提供项目名和入口，`tsconfig.json` 可以提供输出布局。`manifest` 标签只描述路径分类。
清单如何影响绑定与外部依赖判断见[构图上下文](build.md#清单与构图上下文)。

`go.mod`、`pyproject.toml` 和 `package.json` 分别使用 `x/mod/modfile`、`go-toml/v2` 和 `encoding/json`。
格式适配器从语法树提取脱离 parser 的元数据，发布到 Document 的 Manifest 属性，保留名称与版本的
源码位置。直接声明的项目名、版本及 project、build-system、workspace 结构存在性可查询；
依赖约束、版本求解、构建执行及动态版本计算不在该能力范围内。

- go.mod 声明的 Module 通过 declares 与材料连接；只提供清单也能保留模块身份。
  源码所属 Package 通过 contains 归属该 Module，组织与导入解析共用模块上下文。
- pyproject.toml 的 project 名和 package.json 的 name 是打包项目元数据，不能直接替代 Python
  import Package 或 JS/TS 文件 Module，也不能自动判定工程 Component。
- pyproject 支持普通、引号、点号和内联表的单行字符串元数据。多行字符串及不支持的字段值
  保留 unsupported_manifest 诊断；没有静态 version 不代表项目没有版本。

显式提供的 go.mod 声明优先于同根的 ModulePath / Component.GoModule 提示，冲突发布
conflicting_module_context 诊断。不同根按最近模块边界组织，嵌套 module 是独立所有者。
补充清单会在下一次 Build 重新组织和绑定；同一快照中替换清单内容仍属于材料冲突。
默认规则按路径添加 manifest 标签，解析失败仍保留该标签；失败清单不发布猜测的元数据或声明。
修改标签规则不会改变格式识别与清单解析；为普通文件添加 manifest 标签也不会使其产生清单语义。

```cypher
MATCH (d:Document)
WHERE 'manifest' IN d.tags
RETURN d.path, d.manifestFormat, d.manifestName, d.manifestVersion
```

```cypher
MATCH (d:Document {path:'go.mod'})-[:declares]->(m:Module)-[:contains]->(p:Package)
RETURN d.path, m.name, p.qualifiedName
```

## 源码材料

源码 Document 提供完整 Content，源码位置从该内容的起点计算：

```go
codegraph.Document{
    Path:    "src/main.go",
    Content: []byte("package demo\nfunc Entry() {}"),
}
```

适配器从支持的源码中提取事实。解析能力与关系绑定能力分别声明。
没有语言适配器时仍保留 Document 节点，并以 unsupported_language 报告覆盖缺口，
保留路径结构，不产生语言声明与语义关系。是否纳入非代码材料由调用方选择。
源码解析失败同样保留材料身份及文档级诊断，不补造声明。

Extractor 统一分类与提取材料，返回可独立传给 Builder 的 Facts。
Facts 保留完整只读构图材料，可跨快照复用；公开字段用于生产侧检查与依赖探索。
消费侧通过 Document 节点及其 declares、encloses 关系读取文件结构，见 [查询示例](backend/query.md#从-graph-读取文件结构)。

调用方可用 `ExtractionOptions.Cache` 在共享 Extractor 内复用单文件事实，
Builder 的材料提交接口也支持 `Options.ExtractionCache`。会话只保留每个路径最近一次探索的材料，
共享缓存可同时保留同一路径的多个版本。两者在同一次提取中复用 `MaterialKey`，未启用缓存的一次性构图跳过摘要计算。
缓存只保留独立于 parser 的原始事实，各快照仍按自身的 Component 和解析规则组织并绑定关系。
缓存由调用方限定生命周期、文档版本数和源码字节容量，达到容量后正常提取而不新增缓存。
缓存命中不绕过 Graph 的范围、接纳及构建预算；语言注册表只读。

### 声明文档与 Marker

Documentation 保存绑定到声明的普通文档原文及源码位置，在单文件 Facts 和 Graph 节点中使用同一契约。
语言适配器依据已有语法树识别归属，保留注释定界符和字符串语法；清理、摘要及上下文注入由消费者负责。

spec、case、rule、link、doc 是声明上的结构化意图标记，保留内容及源码位置。
其中 doc 仅来自显式 `+doc` marker；普通文档不会自动成为意图标记。
图提供这些代码事实，消费者决定如何用于评审或检查。

## Gitlink 材料

### 父仓中的子仓边界

Git mode 160000 的树条目只记录子仓路径与固定 commit。调用方将其作为 Document 提供，
CodeGraph 保存父仓事实，不展开子仓源码。gitlink 本身不声明依赖；导入关系来自源码 import。
Git 元数据读取及包名映射仍归调用方。

```go
codegraph.Document{
    Path:    "sdk",
    Gitlink: "0123456789abcdef0123456789abcdef01234567",
}
```

Content 必须为空，commit 为完整的 40 或 64 位十六进制对象 ID。
Extract 返回带 Gitlink 的事实；入图后仍是 Document，可通过 Node.Gitlink 或 n.gitlink 查询版本。
此材料不需要语言适配器，也不产生 unsupported_language；其位置仅标识逻辑路径，字节范围为空。

### 导入如何连接

语言适配器按自身规则计算 import 路径；路径位于显式 gitlink 内时，从导入方 Document
向 gitlink Document 建立 imports。每个导入位置保留独立证据，Basis 为 gitlink_boundary。

- JS/TS/TSX 相对路径支持直接指向边界或其内部路径。
- Python 使用模块路径规则：显式相对导入可为 exact，绝对导入仍为 constrained。
- Go 使用调用方提供的 ModulePath / Component.GoModule 组织 Module 与 Package，并将模块内导入换算为路径。

路径前缀按目录段匹配，sdk-extra 不属于 sdk。@example/sdk 等包名不能从 commit 推断，
缺少路径证据时仍保留未解析导入。内部 Module、Package、声明与调用需要子仓源码；
连接到边界不证明内部符号绑定已经完成，相关缺口仍保留。

```cypher
MATCH (source:Document)-[r:imports]->(gitlink:Document)
WHERE 'gitlink_boundary' IN r.bases
RETURN source.path, gitlink.path, gitlink.gitlink, r.confidence
```

### 子仓快照

同一 Graph 中，gitlink 及其后代材料不能同时存在：父仓固定 commit 与任意子仓工作区源码
不构成同一份快照。检查覆盖新批次、此前入队和已发布的材料。
需要分析内部源码时，由调用方另建子仓快照。

## 接纳、冲突与预算

输入在接纳时复制，调用方可在提交返回后复用缓冲区。相同路径、材料类型与内容重复提交保持幂等；
内容、commit 或材料类型冲突时拒绝该次提交，保留已发布图。
提取缓存同样包含材料类型和内容身份，避免跨材料或跨版本复用错误事实。

材料接纳和构建受有限预算约束。gitlink commit 字节计入材料容量，Document 和 Node 数量
沿用构建预算；Directory、located_in 及其证据也计入节点、关系与证据预算，不增加 Document 计数。
不会触发额外读取或下载。失败批次不发布部分图，构建与等待的取消语义见[取消与容量](build.md#取消与容量)。

## 图中表达

每份材料对应一个 Document 节点，Go 常量为 DocumentNodeKind，Cypher 标签为 Document。
源码通过 declares 连接声明或组织贡献，通过 in_namespace 连接语言确定的组织根；
Package、Module 等实体通过 contains 组织直接成员。路径层级通过 located_in 连接到 Directory，
路径对应的语言语义由语言适配器解释。
Document 的来源身份与 Namespace 的成员身份各有职责，允许多个文件贡献同一个组织。

gitlink 只保留材料边界及指向它的导入证据，不产生内部声明。
组织的身份、嵌套和贡献位置见 [命名空间组织](backend/namespaces.md)，节点与关系词汇见 [图模型](backend/kinds.md)。

### 共享分类与消费策略

CodeGraph 维护通用材料命名约定，消费者追加自身领域规则；是否解析、评审或仅提供上下文由消费策略决定。
测试文件保留 `test` 标签，即使消费方选择评审它。不要通过删掉某类内置规则来表达选择例外，
否则新补充的语言或生成器约定无法自然进入消费侧。

内置规则还覆盖 Cap'n Proto 产物、Rust/Ruby/Java/Kotlin/ArkTS 测试命名、常见包管理器依赖目录、
框架构建目录与工具缓存。生成产物后缀及常见依赖/构建/缓存目录按规则忽略大小写。
规则只表达路径约定，不证明生成过程。`rpm/`、`pkgs/`、`_packages/` 等含义模糊的目录不自动归为依赖；
`.yarn/patches/` 是可由作者维护的补丁，不归为依赖产物。消费者仍可显式配置这些路径的用途。
