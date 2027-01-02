# Graph 与三个观察层次

一次构建发布一张只读 Graph。原始 Node 和 Relation 保存声明、组织、源码项、依赖及证据。
Symbol、Document、Directory 是同一张图的三个观察层次。查询可以在一层内遍历，也可以回到原始关系核对依据。

[Semantic IR](../compiler/README.md#编译阶段与术语) 以图结构保存编译期间推导所需的作用域、值和候选。
Symbol Graph 只呈现已发布声明之间的关系。例如导入项参与名称绑定，调用者通过 `calls` 直接连接目标声明。
[能定位到文件的导入](#模块导入和声明使用)还可以独立贡献文件依赖。

从细到粗聚合依赖的过程称为 **Graph Coarsening（图粗化）**。例如，把跨文件调用的两端投影到
各自的文件，再把跨目录的文件依赖投影到各自的直接父目录。同一对端点上的多条依赖合并为一条边，
这条边保留支撑它的原始关系 ID。文件链接和目录归属也可在各自的层次查询。

[分析深度](../compiler/pipeline.md#分析目标与执行计划)决定本轮推导哪些事实，图的层次决定如何查询这些事实。
例如 O1 可以构建文件依赖，再从文件依赖追溯到跨文件调用。未推导的文件内角色需要用 O2 重新分析才能补充。

物理归属与原始依赖的保存方式见[关系存储](../resource.md#关系存储)。

全仓材料和局部材料共用这个模型。材料覆盖范围决定能证明哪些关系。

```text
Symbol Graph       Entry ──calls──▶ Work
                    │                │
Document Graph   api.go ──depends_on──▶ lib/work.go
                    │                       │
Directory Graph     . ────depends_on──────▶ lib
```

读图时可以从目录依赖 `. → lib` 找到文件依赖 `api.go → lib/work.go`，
再用 `SourceRelationIDs` [回查聚合证据](query.md#回查聚合证据)，定位 `Entry` 调用 `Work` 的源码位置。

[原生查询](query.md#查询三层图)与 Cypher 共用同一套依赖投影。每个有向端点对保留一条直接依赖，
取原始证据中最高的置信度，并按 ID 排列支持这条依赖的原始关系。两条路径都只读已发布的图。

## 按范围读取

`g.View()` 遍历原始发布事实，包含跨层关系。用 `g.Symbols()`、`g.Documents()` 或 `g.Directories()`
选择同一张图的观察层次。视图借用发布表和派生索引，不建立 Cypher 索引。
需要长期保存图并单独处理分析报告时，可保存 `g.Facts()` 返回的 `GraphFacts`。
它共享同一组只读表，支持上述原生读取方法，生命周期独立于分析报告和查询缓存。
`Within` 根据仓库相对路径筛选有明确归属的节点。孤立节点保留，边的两个端点都必须入选。

```go
files := g.Documents().Within(func(path string) bool {
    return strings.HasPrefix(path, "src/")
})
for edge := range files.Relations(codegraph.DependsOn) {
    for _, id := range edge.SourceRelationIDs {
        proof, ok := g.SourceRelation(id)
        if ok {
            fmt.Println(proof.Kind, proof.Location.Path)
        }
    }
}
```

节点按 ID 遍历。关系先返回聚合依赖，再返回直接关系，各组内按 ID 排序。
`Relations` 的参数精确匹配关系种类，省略时读取该层全部关系。
迭代器为稳定顺序暂存匹配的键，逐条生成独立的返回值。修改返回值不会改变图。
需要完整切片时仍可调用 `g.Nodes()` 和 `g.Relations()`。只需要原始规模时使用 `g.Size()`。

## 由外向内理解依赖

对于仓库中的一个声明，CodeGraph 优先查明**其他文件中的哪些声明直接使用了它，以及如何使用**。
Symbol 的建模价值取决于其影响能跨越多大的声明边界。跨文件的 Symbol 关系既能定位具体使用方，
又能支撑文件和目录两层的依赖分析。

分析质量从外向内衡量。先核对跨 package 或 module 的仓内声明及其使用方，再核对同一范围内
跨 Document 的引用，随后补全文件内部的声明关系。这个优先级不限定解析顺序。
例如 `Entry` 通过局部变量 `x` 调用另一个文件中的 `Work`，推导 `x` 的类型可能是建立这条边的前提。
只要局部细节的不确定性不影响外层依赖的判断，就可以保留这种不确定性。
局部变量是否需要独立节点，见[局部绑定与依赖归属](../admission.md#局部绑定与依赖归属)。

**保留证据能够支持的最细粒度。** 能定位声明时，保留使用位置、目标及[绑定依据](relations.md)。
若只能确定目标文件，保留文件层面的依赖证据。若只能定位到模块，保留模块关系，
不把依赖分摊到模块中的每个文件。目标仍有歧义时，保留候选及其置信度。没有候选时，按分析计划和发布策略保留使用位置与适用的诊断。

同一对文件间可能有多条独立证据。上例中，即使 `Entry → Work` 漏掉，`api.go` 对
`lib/work.go` 中另一个类型的引用仍能支撑文件边。反过来，若漏掉唯一一条跨文件依赖，
目录边也可能随之丢失。检查[依赖覆盖](../verifier/corpus.md#依赖覆盖)时，应分别核对目标声明、文件对和目录对。

## 结构投影与社区发现

固定快照、材料归属和目录层级后，结构投影由已发布的证据确定。上例中，`Work` 的声明位于
`lib/work.go`，把依赖端点投影到直接父目录就得到 `lib`。投影会合并同一对端点的证据，
仍可沿原始关系核对具体声明。

[社区发现](query.md#从选定关系发现社区)回答哪些节点或关系适合归到一起。它在调用方选定的子图上运行，
结果独立于构建时发布的三层索引。这里要区分两个问题。

- **同一张图可以有多种合理结果。** 选用不同的算法、阈值或偏好，可能得到不同的分组。固定输入、算法、参数和确定性的策略时，调换节点和边的输入顺序不影响结果。
- **同一次发现可以有重叠。** 例如 `Work` 同时参与两个调用链。按边分组时，这两个调用链可以分属不同社区，`Work` 同时属于两组。它的文件和目录归属保持不变。

## 节点与关系

三层共享只读 [Cypher 查询](query.md#查询三层图)。调用方选择遍历的关系与路径长度。
`depends_on` 只连接文件对或目录对。Symbol 路径保留每一步的具体关系。

| 层级 | 节点类型 | 关系类型 | 直接关系 |
|---|---|---|---|
| Symbol | `SymbolKind`，与 `Find` 一致的声明 | `SymbolRelationKind` | 直接调用、读写、类型使用、捕获、继承、实现、覆写、成员和词法嵌套 |
| Document | `DocumentKind`，普通文件、symlink、gitlink | `DocumentRelationKind` | 跨文件依赖 `DocumentDependsOn`、文件链接 `DocumentLinksTo` |
| Directory | `DirectoryKind`，已发布目录 | `DirectoryRelationKind` | 跨目录依赖 `DirectoryDependsOn`、子目录到直接父目录的 `DirectoryLocatedIn` |

三个层次使用[独立的枚举](../../pkg/levels.go)，节点沿用 Graph 的 ID。Symbol 取可定位的声明，
保留函数、类型和成员等具体类别。导入项、使用位置和没有唯一源码位置的合成组织节点可从原图读取。
Document 按材料身份区分普通文件、符号链接和 gitlink，材料分类仍读 Tags。
Directory 取已提供材料的祖先目录，根目录为 `.`。包和模块的语言含义见[命名空间](namespaces.md)。

## 直接关系如何形成

1. CodeGraph 在[准入](../admission.md)之后登记各层节点，保留孤立节点。原图的 Node 和 Relation
   是共同事实来源。端点未发布时，不从名字、相邻目录或其他版本补出节点。
2. Symbol Graph 记录声明间的直接依赖与包含关系，保留自递归。Document Graph 依据声明的
   源码位置或已有 Document 端点，聚合跨文件的语义依赖。文件顶层调用、已定位到文件的模块导入和资源引用
   可以提供文件关系证据，即使它们没有两个声明端点。
3. Directory Graph 沿已发布的 `located_in` 找到文件的直接父目录，聚合跨目录的文件依赖。
   同一文件或目录内部的依赖保留在更细的层次。目录依赖不自动传播到所有祖先。

原始关系由种类和两端节点共同确定层次。例如递归调用的两端都是 Symbol，顶层调用的来源是 Document。
前者带有 `level='symbol'`，后者仍可跨层查询。指向文件的 `links_to` 属于 Document 层，指向目录的同类关系跨层。
只有目录之间的 `located_in` 属于 Directory 层。

只有派生的 `depends_on` 按源 ID 和目标 ID 分组，索引保存原始 Relation ID。两次调用可以共同支撑一条
文件依赖，每次调用的位置、置信度与 Evidence 仍可分别追溯。原始词表见 [图模型与 Kind](kinds.md)，
证据合并与精度规则见[关系与证据](relations.md)。

## 模块导入和声明使用

内部 Semantic Graph 保留作用域、导入项、导出表和使用位置的绑定结果，供后续 Pass 继续推导。
Symbol Graph 只呈现声明之间的关系。完整发布图还可以提供 `binds_to` 和 `aliases` 等导航事实，
应用[分析预设](../admission.md#发布实体选择)隐藏这些源码项时，导入的文件证据仍然有效。

例如 `app/use.ts` 从 `api/index.ts` 导入 `run`，后者转导出 `lib/work.ts` 中的 `work`。
当 `start` 调用 `run()` 时，Symbol 层只有一条直接调用 `start ─calls→ work`。
Document 层可以分别回答三个问题。

| 文件依赖 | 直接证据 |
|---|---|
| `app/use.ts → api/index.ts` | `imports` 解析到入口文件 |
| `api/index.ts → lib/work.ts` | 转导出的 `imports` 解析到实现文件 |
| `app/use.ts → lib/work.ts` | `calls` 绑定到了实现声明 |

删除调用后，前两条依赖仍然成立。具名导入、纯类型导入、侧效应导入和星号转导出都可能证明静态文件依赖。
这些证据不表示模块一定在运行时加载。一个语句中的多个导入项共享同一条模块解析证据。
转导出的最终声明和导航链上的别名不会额外贡献文件边。

只有模块解析明确给出目标文件时才投影导入依赖。Python 包可以指向 `__init__.py`，
Go 导入只能定位到 Package 时保留包关系，即使快照里恰好只有一个包文件也不据此推断文件依赖。
导入遇到 gitlink 时依赖止于该材料。外部模块、缺失目标和同文件导入不产生跨文件边。
[投影测试](../../internal/engine/document_dependencies_test.go)核对两种发布范围的边、证据及局部补料结果。

## 原生关系和聚合关系

文件符号链接 `links_to` 和目录父子关系 `located_in` 直接来自材料结构。它们只在两端都属于
同一层时进入该层。指向目录的文件链接、文件到父目录的归属仍可在原图查询。
同一对子目录和父目录可以同时存在 `located_in` 和 `depends_on`，分别回答归属和依赖问题。

直接关系在[构图](../analysis.md)时建立，路径由[查询](query.md)按端点和跳数计算。
文件依赖的可达性不能单独证明函数之间存在连续调用链。
