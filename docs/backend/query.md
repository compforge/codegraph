# 查询 Graph

所有查询读取一次成功发布的快照。需要其他材料时，先通过 [Batch 补料](../analysis.md#异步构建与补料)，
再从新结果查询。[分析级别](../analysis.md#选择分析目标)控制推导深度，[图层](graph.md)决定查询的端点和关系。

| 想查什么 | 从哪里开始 |
|---|---|
| 哪些声明依赖目标，哪些测试文件可能受影响 | [按依赖查询](#按依赖查询) · [反查候选测试](#从改动文件查找候选测试) |
| 文件或目录之间为何存在依赖 | [选择路径粒度](#选择路径的粒度) · [回查聚合证据](#回查聚合证据) |
| 声明属于哪个组织、在何处使用 | [共同归属](#查询-namespace-归属) · [文件结构](#从-graph-读取文件结构) · [源码导航](#读取调用与引用位置) |
| 如何解释查询结果或进一步分组 | [证据和属性](#查询关系与证据) · [社区发现](#从选定关系发现社区) |

## 查询三层图

读取完整的图层投影时，使用 `g.SymbolIDs()`、`g.DocumentDependencies()` 和 `g.DirectoryDependencies()`。
它们直接遍历发布索引，按 ID 排序并返回独立副本，和 `Nodes()`、`Relations()` 一样受构图规模约束。
依赖关系的 `SourceRelationIDs` 可用于回查证据。只需要这些结果时无需创建 Cypher 索引。

过滤、路径和属性查询使用 `g.Query(ctx, cypher, params)`。首次调用时按发布图建立双向邻接索引，
结果行数、字节数和超时由查询预算控制。调用方按以下顺序把业务问题映射到查询。

1. **选层级**。需要连续调用链时选 Symbol，关注文件或目录之间是否可达时选 Document 或 Directory。
2. **选 Kind**。根据下表确定这一层的节点类别和关系类型。跨层取证时显式写出各端点的类别。
3. **写 Cypher**。用参数绑定起点或候选集合，用箭头确定方向，用路径上限控制跳数。排序、权重和分组策略由调用方决定。

每个节点仍用具体的 NodeKind 作标签。层内节点的 `level` 标识观察层次，`levelKind` 对应这一层的节点枚举。
层内关系也带 `level`，关系类型使用 Cypher 边标签或 `r.kind`。

| level | 节点标签与 levelKind | 可查询的直接关系 |
|---|---|---|
| `symbol` | `Function`、`Method`、`Class` 等具体声明，levelKind 与标签一致 | `uses`、`calls`、`reads`、`writes`、`uses_type`、`captures`、`extends`、`implements`、`overrides`、`contains`、`encloses` |
| `document` | `Document`，按材料分为 `file`、`symlink`、`gitlink` | `depends_on`、`links_to` |
| `directory` | `Directory`，levelKind 为 `Directory` | `depends_on`、`located_in` |

[物理归属](kinds.md#物理归属)可以跨层查询。Symbol 到 Document、Document 到 Directory 的边都省略 `level`。
子目录到直接父目录的边带 `level='directory'`。例如查找某个方法所在的文件、目录和上一级目录。

```cypher
MATCH (:Method {name:'Run'})-[:located_in]->(d:Document)-[:located_in]->(p:Directory)-[:located_in]->(parent:Directory)
RETURN d.path AS file, p.path AS dir, parent.path AS parent
```

### 按依赖查询

当任务只关心直接语义依赖，可以用 `g.RelationsFrom(id, codegraph.Uses)` 查使用目标，
或用 `g.RelationsTo(id, codegraph.Uses)` 反查使用方。两者都保留实际的关系种类和证据。
`Uses` 与 `Calls` 一起传入时，每条匹配的关系也只返回一次。

```cypher
MATCH (s)-[r]->(t)
WHERE r.uses = true
RETURN s, r, t
```

`r.uses = true` 与 Go 的 `r.Kind.IsUse()` 对应，涵盖 `uses`、调用、读写、类型使用、捕获、资源使用和类型或方法契约。
只关注声明间依赖时再加 `AND r.level = 'symbol'`。仅凭导入也可建立的文件依赖用 `depends_on` 查询。

精确匹配 `[:uses]` 或 `r.kind = 'uses'` 只返回尚未细化的依赖。若要查调用，直接使用 `[:calls]`。
[关系细化](../compiler/analysis.md#依赖发现与细化)后，一次调用对同一目标只存一条 `calls` 边。

### 从改动文件查找候选测试

如果上游只要列举测试文件，可直接用项目的测试发现规则。若要找出**哪些测试可能受这次改动影响**，
可以从 `O1` 开始。在同一快照中提供实现、测试及中间依赖文件，沿 Document Graph 的 `depends_on` 入边反查。
下面以两跳为例，`isTestFile` 由调用方提供。

```go
g, _, err := codegraph.Analyze(ctx, snapshot, documents, codegraph.Options{Level: analysis.O1})
if err != nil { return err }
rows, err := g.Query(ctx, `
    MATCH (dependent:Document)-[:depends_on*1..2]->(:Document {path:$path})
    RETURN DISTINCT dependent.path AS path ORDER BY path`, map[string]any{"path": "math.ts"})
if err != nil { return err }
for _, row := range rows {
    path := row["path"].(string)
    if isTestFile(path) {
        fmt.Println(path)
    }
}
```

例如 `add.test.ts → helper.ts → math.ts`。先反查再筛选，才能经过普通源码文件 `helper.ts` 找到测试。
[回归用例](../../internal/engine/analysis_level_test.go)覆盖了测试只通过副作用导入依赖辅助文件的情况。

调用方根据项目选择跳数和测试发现规则。文件路径只证明静态依赖，无法保证覆盖所有运行时行为。
需要检查同一文件内的符号使用点时再选 `O2`。缺少测试文件或中间依赖时应先补充材料。

### 选择路径的粒度

查询给定文件之间两跳以内的依赖路径。端点由调用方指定，中间文件只需已在同一快照中发布。

```go
rows, err := g.Query(ctx, `
    MATCH p=(a:Document)-[:depends_on*1..2]->(b:Document)
    WHERE a.path IN $paths AND b.path IN $paths
    RETURN p`, map[string]any{"paths": []string{"a.go", "c.go"}})
if err != nil { return err }
for _, row := range rows {
    path := row["p"].(codegraph.Path)
    for _, edge := range path.Relations {
        fmt.Println(edge.Source, edge.Target, edge.SourceRelationIDs)
    }
}
```

若 `a.go` 的 Entry 调用 `b.go` 的 Other，而 `b.go` 的 Forward 调用 `c.go` 的 Save，
这条文件路径成立。要证明 Entry 能调用到 Save，必须沿同一声明继续。下面的查询从目标反查
两跳内的调用方，文件内的调用也占一跳。

```cypher
MATCH p=(caller)-[:calls*1..2]->(target {id:$id})
WHERE caller.level = 'symbol'
RETURN caller.path, p
```

查询直接依赖某目录的目录，并要求至少有一条调用证据。

```cypher
MATCH p=(:Directory {path:$path})<-[d:depends_on]-(:Directory)
WHERE 'calls' IN d.sourceKinds
RETURN d, p, d.level AS level
```

### 回查聚合证据

`depends_on` 每对有向端点只有一条直接边。其 `sourceKinds` 是去重排序的原始关系类型，
`sourceRelationIds` 是按 ID 排序的全部原始关系标识。两者不能按下标配对。
`confidence` 取所有独立证明中的最强值。需要某一类证据的位置或精度时，使用
`edge.SourceRelationIDs` 作为参数 `ids` 在同一快照回查原始关系。

```cypher
MATCH ()-[r]->() WHERE r.id IN $ids RETURN r ORDER BY r.id
```

查询直接导入的文件时，使用 `WHERE 'imports' IN d.sourceKinds`。同一对文件可能同时有 `calls` 和
`imports` 证据。导入项间的 `aliases` 只用于[源码导航](#读取导入导出与修饰关系)。

聚合边没有单一的发生位置，返回的 Relation.Location 为零值，Evidence 见原始关系。
无类型限制的 Cypher 关系匹配也会包含聚合边。只统计原始关系可使用
`WHERE r.kind <> 'depends_on'` 或 `g.Relations()`。发布报告、直接 Go 邻接访问器只统计或返回原始事实。

## 查询 namespace 归属

对输入文件或声明，可查询其所在的 Package、Module、Namespace 等组织，以及多个节点的共同祖先。
例如寻找两份文件的共同 Go module 或 Python package：

```go
matches, err := g.CommonNamespaces(ctx, []string{
    codegraph.DocumentID("app/a.go"),
    codegraph.DocumentID("lib/b.go"),
}, codegraph.NamespaceOptions{
    Kinds: []codegraph.NodeKind{codegraph.Package, codegraph.Module, codegraph.Namespace},
})
if err != nil { return err }
for _, match := range matches {
    fmt.Println(match.Node.Kind, match.Node.QualifiedName, match.Depth, match.Confidence)
    for _, path := range match.Paths {
        for _, relation := range path.Relations {
            fmt.Println(relation.Kind, relation.Confidence, relation.Evidence)
        }
    }
}
```

`NamespaceAncestors(ctx, nodeID, options)` 查询单节点的祖先，namespace 本身也在结果中。
默认要求 exact 归属；若接受候选关系，可显式设置 MinConfidence。结果按距离由近及远，
每个结果包含从各输入出发的路径与证据；Document 的第一条关系是 in_namespace。
空结果表示当前图无法证明共同归属。语义与语言边界见 [命名空间组织](namespaces.md#祖先与共同归属)。

## 从 Graph 读取文件结构

通过 declares 取得文件贡献的声明，通过 encloses 取得声明的词法父子关系，按源码位置排序即可
组织文件的符号 outline。顶层父节点是 Document；Package / Module 等合成组织不进入词法树。
此 outline 是消费侧投影，全部输入来自图的节点和关系：

```cypher
MATCH (:Document {path:$path})-[:declares]->(n)<-[:encloses]-(parent)
RETURN parent, n
ORDER BY n.startByte, n.id
```

直接子级可用 `g.RelationsFrom(parentID, codegraph.Encloses)` 读取，返回顺序按源码位置确定；
`g.Node(edge.Target)` 返回声明及名称位置。递归投影树时使用节点 ID 连接，不能按名称连接。
类型的语义成员则查询 contains：Go 接收者方法可能在另一个文件，不应被搬进类型文件的 outline。

`Node.Location` 是完整声明范围，`Node.NameLocation` 是名称 token / 捕获范围，均使用零基字节
偏移、左闭右开范围和一基行列。合成组织、Document 或提取器未提供名称位置时，NameLocation 为 nil。

此视图覆盖 Graph 已保留的声明，不等于完整 AST。缺失声明仍由 `analysis.GraphReport` 的覆盖诊断说明；
补入依赖可以丰富 contains / calls 等语义关系，同一文件的 encloses 结构保持不变。

## 读取调用与引用位置

具体 occurrence Kind 保留源码导航位置，例如 `CallSite`、`ReadSite`、`WriteSite` 和 `TypeUse`。
目标缺失时仍可查询已识别的发生点：

```cypher
MATCH (use:CallSite)-[:occurs_in]->(owner)
OPTIONAL MATCH (use)-[binding:binds_to]->(target)
RETURN use, owner, binding, target
```

`g.RelationsFrom(useID, codegraph.BindsTo)` 返回候选目标及其证据；裸导入名先绑定 Import，
沿 `aliases` 可继续导航。声明依赖可以[按依赖查询](#按依赖查询)或选择 Calls 等具体种类，
不会把 occurrence 绑定重复计入 Calls。具体词表与语义说明见 [图模型与 Kind](kinds.md)。

没有 binds_to 不保证存在 unresolved 诊断，例如语言内建对象或未发布的局部绑定也可能没有目标。
关系查询为空时，结合材料范围、Capabilities 和局部诊断判断原因。使用节点覆盖已提取的源码结构，
不保证静态分析识别了所有调用或引用；语法回退适配器目前仍主要提供声明结构。

## 读取导入、导出与修饰关系

Import / Export 以每个源码项为单位，目标缺失时仍有位置与名称信息。`Node.Binding` 保存源码
说明符、导入名、本地名、公开名、形式和 typeOnly；这些属性也可直接用于 Cypher 过滤。

```cypher
MATCH (i:Import {localName:'localFoo'})
OPTIONAL MATCH (i)-[:aliases]->(public:Export)
RETURN i, public
```

继续沿 aliases 可追溯具名转导出；namespace 别名连接组织，通配项只保留来源规则，侧效应导入
不建立 aliases。`Module / Namespace -[:exports]-> Export` 读取显式公开绑定，`occurs_in` 读取
源码归属。使用 Nodes / Node 或 Cypher 获取这些项；Find 只查询声明。

```cypher
MATCH (modifier:DecoratorUse)-[:decorates]->(declaration)
OPTIONAL MATCH (modifier)-[:binds_to]->(definition)
RETURN modifier, declaration, definition
```

修饰器定义缺失不影响“修饰了哪个声明”这一源码关系。业务角色由消费方解释。

## 读取声明签名

`Node.Signature` 是声明头原文，`SignatureLocation` 指向对应源码范围，保留类型、参数及修饰符，
排除函数或类的实现体。支持 Go 声明以及 Python、JS/TS 的受支持声明；缺少提取规则时两者为空。
例如 Go 的 `func F(x int) int` 与 `func F(x any) any` 在图中可区分，单独修改函数体不改变签名。
签名使用原始语法，不进行格式化、类型求值或兼容性判断。

Cypher 可读取 `n.signature`、`n.signatureStartByte`、`n.signatureEndByte` 和相应行列属性；
`RETURN n` 与直接节点访问返回相同文本和位置。具体声明覆盖见 [语言能力](../frontend/README.md)。

## 读取声明文档

`Node.Documentation` 保留普通声明文档的原文和来源。通过声明身份查找，
避免在消费方再次解析或按裸名称匹配同名方法：

```go
for _, node := range g.Find("work.go", codegraph.Function, "Work") {
    for _, doc := range node.Documentation {
        fmt.Println(doc.Text, doc.Location)
    }
}
```

`Text` 与 `Location` 指定的源码字节完全一致，包含注释定界符、字符串前缀和引号，不做去缩进、
转义求值或摘要。字节范围左闭右开，行和字节列从 1 开始。返回值可独立修改，不影响缓存或图。
消费者负责清理展示文本、生成摘要和选择注入范围。

普通文档与显式 `+doc` marker 分别读取。支持范围由 `Capability.Documentation` 和
`Limitations` 声明；空列表只表示当前规则没有提取到文档。各语言的归属规则见
[语言能力](../frontend/README.md#声明文档)。

## 定位声明与成员

源码声明可直接按路径、类别和限定名查找，不需要在消费方重建 ID 算法：

```go
entries := g.Find("work.go", codegraph.Function, "Work")
for _, entry := range entries {
    callers := g.RelationsTo(entry.ID, codegraph.Calls)
    _ = callers
}
```

Find 按源码位置排序，空 kind 或限定名表示通配。Node、RelationsFrom、RelationsTo 返回独立副本。
声明位置包含起止行列，可用于将变更范围映射到声明；字节范围为左闭右开，行和字节列从 1 开始。

没有单一源码发生位置的组织节点，其 Location 为空；从入向 declares 查询贡献材料。
源码声明的 Class 等节点仍可保留自身位置。组织身份和成员规则见 [命名空间组织](namespaces.md)。

查询 Go 包成员及其来源：

```cypher
MATCH (:Package {name:$package})-[:contains]->(member)<-[:declares]-(source:Document)
RETURN member, source
```

查询结构体直接字段：

```cypher
MATCH (s:Struct)-[:contains]->(f:Field)
RETURN s, f
```

## 查询关系与证据

Query 接受参数化的只读 Cypher，返回 Node、Relation、Path 或普通 Go 值。
[只读图接口](../../internal/backend/graph/reader.go) 直接读取 Semantic Graph 的公开投影。
索引只保存快照内的编号、关系引用和邻接信息，属性按查询需求从发布数据读取。
索引建立失败或取消后可以重试，原生查询仍然可用。

支持单条 MATCH 路径、关联的 OPTIONAL MATCH、WHERE、WITH、分组聚合、排序和分页。
路径可以包含多个定长跳，或一个有明确上限的变长段。每条路径可以重复经过节点，同一条关系最多经过一次。
混合定长和变长段、子查询等未支持的执行计划返回 `ErrUnsupportedQuery`，写操作和过程调用返回 `ErrReadOnly`。
下面的查询只保留两跳以内、每条边都有 exact 证据的调用路径。

```cypher
MATCH p = (a {id: $nodeID})-[:calls*1..2]->(target)
WHERE all(r IN relationships(p) WHERE r.confidence = 'exact')
RETURN target, p, [r IN relationships(p) | r.line] AS lines
```

使用 n.id / r.id 读取源码侧身份；Cypher 的 id(n) 是图引擎内部标识。
Path 的节点顺序表示遍历方向，关系保留存储方向。返回值与底层图隔离，可以由调用方独立使用。
普通值包括 string、int64、float64、bool、null、list 和 map，其他 Cypher 专有值返回错误。

每条关系都有独立的快照内编号，端点相同的关系也能区分。
节点、关系与路径还原为 CodeGraph 领域值并返回独立副本。Documentation、Marker 与 Evidence
同时提供可过滤属性和完整结构投影，由往返契约验证一致性。
查询预算限制时间、路径深度和结果规模，LIMIT 不能独自限制遍历工作量；预算失败返回 error，
不能伪装成完整的空结果。Cypher 范围以锁定的依赖及契约测试为准，不承诺完整 Neo4j 兼容。

### 属性投影

| 对象 | 常用查询属性 |
|---|---|
| Node | id、kind、name、qualifiedName、language、snapshot；有源码位置时提供 path、line、column、endLine、endColumn、startByte、endByte |
| 声明名称位置 | nameStartByte、nameEndByte、nameLine、nameColumn、nameEndLine、nameEndColumn；RETURN n 返回 Node.NameLocation |
| 具体 occurrence Kind | referenceKind 为相应的语义关系名；receiver 为词法接收者线索；name 与位置标识本次使用，QualifiedName 不伪装成已绑定目标 |
| Import / Export | specifier、importedName、localName、exportedName、form、typeOnly；RETURN n 返回 Node.Binding |
| Gitlink Document | gitlink，表示父仓固定的子仓 commit |
| Documentation | documentation 为原文列表，documentationData 为含源码位置的完整结构 JSON；RETURN n 返回 Node.Documentation |
| Marker | markers 为种类列表，spec/case/rule/link/doc 为内容列表，markerData 为完整结构 JSON |
| 原始关系 | id、kind、source、target、confidence、bases、evidenceData 及发生位置 |
| 聚合关系 | id、kind、source、target、level、confidence、sourceKinds、sourceRelationIds |

Node.Kind 对应具体标签。完整类别见 [NodeKind](../../model.go)，某语言实际支持的类别见 Capabilities。
复杂结构提供便于筛选的属性与完整 JSON，返回实体时还原为结构化值。

Relation.Evidence 保存各条 Basis、Confidence 和可选支撑位置；r.bases 用于过滤推导规则，
r.evidenceData 返回完整 JSON，RETURN r 返回结构化证据。例如：

```cypher
MATCH ()-[r:contains]->()
WHERE 'receiver_declaration' IN r.bases
RETURN r
```

`Relation.Confidence` 由 `Evidence[].Confidence` 推导，取独立证据中的最高档；
证据自身的必要推导链取最低档，候选或证据数量增加不会升级。三档从高到低为
`exact`、`constrained`、`speculative`，不使用字符串大小判断强弱。
Go 调用方可用 `r.Confidence.AtLeast(Constrained)`；Cypher 显式列出所需档位：

```cypher
MATCH ()-[r:calls]->()
WHERE r.confidence IN ['exact', 'constrained']
RETURN r
```

Relation、Path、Subgraph 与 `r.confidence` 都保留同一派生值，`r.evidenceData` 保留完整证据。
关系发生与依据的区别见 [关系与证据](relations.md#relation-与-evidence)。

### 意图标记

```go
// +spec=`Calls must preserve source locations`
// +case:id=parallel,expect=`Preserve both call sites`
// +rule=`Do not merge relations by endpoints`
// +link=docs/backend/relations.md
// +doc=`Entry function`
func Entry() { Work(); Work() }
```

Go 从声明文档注释提取 marker；Python 与 JS/TS 从声明前置注释提取，包含 export 包装。
结构化内容原样保留，不求值其中的表达式。marker 作为声明属性参与查询，完整来源保存在 markerData。

## 查询文件引用

显式启用独立的 Node.js 路径语义：

```go
import (
    cg "github.com/compforge/codegraph"
    "github.com/compforge/codegraph/semantics/nodejs"
)

opts := cg.Options{ResourceReferences: nodejs.ResourceReferences()}
```

对 `new URL("./template.html", import.meta.url)`，提供 `src/view.ts` 与
`src/template.html` 后，可查询表达式到文件的关联，无需识别外层消费函数：

```cypher
MATCH (use:ResourceUse)-[:binds_to]->(file:Document)
RETURN use.resourceExpression, use.resourcePath, file.path
```

目标未提供时，查询 ResourceUse 的 `resourcePath`，由调用方获取材料并 `AddDocuments` / `Wait`。
未知路径为空；CodeGraph 不自行读取文件。精简图保留声明到文件的 uses_resource。
规则、支持范围和自定义 API 示例见 [资源引用](../resources.md)。

## 从选定关系发现社区

查询后将候选节点 ID 和筛选过的关系端点交给 `DiscoverCommunities(ctx, ids, links)`。调用方可用节点 ID，也可以先把端点映射为同一空间中的业务 ID。所选 ID 限定子图，忽略未入选的端点和自环。同一对端点的重复或反向关系只保留最大的有效权重。原始方向、置信度和证据仍从查询结果读取。

调用方按关系类型设置 `CommunityLink.Weight`，再传入原始关系的 `Confidence`。有效权重为基础权重乘以证据系数。基础权重须为有限正数，零值默认为 1。未传置信度时系数为 1。三档系数按证据精度排序，分别为 `Exact` 1、`Constrained` 0.75、`Speculative` 0.25。这是社区发现的偏好，静态分析的置信度没有经过概率校准。

```go
// weights 由调用方按 RelationKind 选择。已折算过置信度时省略 Confidence。
link := codegraph.CommunityLink{
    Source: r.Source, Target: r.Target,
    Weight: weights[r.Kind], Confidence: r.Confidence,
}
strength := link.EffectiveWeight()
```

默认使用 [GoGraph Leiden](https://github.com/qiankunli/GoGraph/tree/release/search/community) 对无向图做无权划分。
每对相邻节点贡献一条无向边。节点和邻居按 ID 排序，同一输入换序后得到相同划分。
只改变有效权重时，初始成员划分保持不变。权重仍参与代表节点选择、社区统计、社区收缩以及可选的超边细化。
只有计算边相似度和执行超边细化时才需要将有效权重除以最大值。若归一化使正权重下溢为零，调用返回错误。

Leiden 划分中每个 ID 恰好出现一次，孤立点各自成组。两种算法都按最终成员统计社区。内部加权度为一个节点与组内邻居之间的有效边权之和。`Representative` 取内部加权度最高的节点，并列时取 ID 最小者，单点的代表为空。等权时这一规则与按内部邻居数选择一致。

| 边的范围 | 无向边数 | 有效权重之和 |
|---|---|---|
| 两端都在组内 | `InternalEdges` | `InternalWeight` |
| 只有一端在组内 | `BoundaryEdges` | `BoundaryWeight` |

每条内部边只计一次。统计保留调用方的权重尺度，权重总和溢出 `float64` 时返回错误。

对目录路径使用 `DirectoryLevels(dirs)` 可以逐层收缩。每轮返回原目录到当前祖先的映射，最深的一层先上浮，直到根目录 `.`。将节点和边的两端按同一份映射投影，再运行社区发现。调用方选择停止条件和工程边界。

### 选择互斥或重叠社区

`DiscoverCommunitiesWithOptions` 与默认入口共享同一份无向投影规则。算法只处理调用方选定的 ID 和关系端点，发现结果独立于 Graph。`CommunityResult.Memberships()` 将每个 ID 映射到本次结果中所有包含它的社区下标。代表节点可以重复，不能用来标识社区。

| `Algorithm` | 分组对象 | 节点归属 | 算法参数 |
|---|---|---|---|
| `Leiden{}`（默认） | 节点 | 恰好一个社区 | 按无权拓扑计算模块度 |
| `LinkCommunities{}` | 去重后的无向边 | 继承所有相邻边的社区，孤立点独立成组 | `MinSimilarity` |

例如，两个三角形 `a-b-x` 和 `c-d-x` 只共享节点 `x`。下列调用返回两个社区，`x` 同时属于两组。

```go
result, err := codegraph.DiscoverCommunitiesWithOptions(ctx, ids, links, codegraph.CommunityOptions{
    Algorithm: codegraph.LinkCommunities{MinSimilarity: 0.5},
    Policy:    codegraph.CommunityPolicy{MaxOverlapRatio: 0.4},
})
```

[Link Communities](https://doi.org/10.1038/nature09182) 在这里使用固定阈值的单链接聚类。对共享端点 k 的两条边 (i,k)、(j,k)，分别取 i、j 的邻居集合并加入各自自身。每个邻居使用相应的有效边权，自身取相邻边权的平均值。加权 Jaccard 相似度取各坐标最小值之和除以最大值之和，缺失坐标按零计算。等权时即普通 Jaccard 相似度。相似度达到阈值的边归入同一组，沿此规则传递合并。阈值越大，分组越细。`MinSimilarity` 取 (0,1]，零值使用 0.5。调用方选择阈值，库不搜索最优切分层级。邻居多的节点会产生大量相邻边对，可先筛选关系并用 context 限时。

`AssignedLinks` 给出该组实际分到的无向边，端点按 ID 升序排列，权重已折算置信度，单位权重沿用零值。每条边在全部社区中恰好归属一次。边数和权重均按成员集合计算。两端均为共享成员的边可以在多个社区内出现，核对唯一归属时应读取 `AssignedLinks`。

### 限制两个社区的重叠度

`CommunityPolicy.MaxOverlapRatio` 取值范围为 [0, 1]。零值关闭限制，1 允许完全重叠。
重叠度等于共享节点数除以较小社区的节点数。上例中两个三角形的重叠度为 1/3，
上限为 0.4 时保留两组，设为 0.3 时合并。单个节点可以参与任意多个社区。

`MinSimilarity` 决定初始边分组。随后按每组首条边的端点顺序处理各组，在先前组中选择重叠度
最高且严格超过上限的一组合并，并对并集重新检查，直到所有社区对满足限制。
合并保留全部边及孤立点。Leiden 返回互斥划分，天然满足重叠度限制。

### 在互斥划分上应用策略

同一批节点和关系可以有多种划分。例如，某个节点在两个社区各有一个邻居。调用方可以把倾向于留在一起的节点集合（超边，net）交给 `DiscoverCommunitiesWithOptions`，在 Leiden 初始划分上调整边界。`CommunityPolicy` 只调整本次发现的结果，Graph 和参与统计的关系保持不变。单节点移动要求唯一的原社区，因此 `LinkCommunities` 收到非空移动策略时会返回错误。

```go
result, err := codegraph.DiscoverCommunitiesWithOptions(ctx, ids, links, codegraph.CommunityOptions{
    Algorithm: codegraph.Leiden{},
    Policy: codegraph.CommunityPolicy{
        Nets: [][]string{{"a", "x"}, {"d", "e", "f"}},
        AllowMove: func(id string, destination []string) bool {
            return len(destination) < 8
        },
    },
})
```

- **偏好**。每个集合按入选 ID 去重，忽略空集合。一个集合触及 λ 个社区时产生 λ−1 的成本。可传入多个相互重叠的集合，每个集合独立计分。`InitialConnectivityCost` 和 `ConnectivityCost` 分别给出调整前后的成本总和。
- **限制**。只考虑沿原有边移入相邻社区的单节点移动。移动须降低总成本，保持原社区连通，且不增加跨社区边的有效权重总和。孤立点仍然单独成组。代表节点和边数按最终划分计算。
- **选择**。按节点 ID 顺序扫描一轮，优先选择成本降幅最大的目标，然后比较与目标相连的有效权重总和，最后取相邻节点 ID 最小的目标。`AllowMove` 收到移动前按 ID 排序的目标成员，可否决候选，继续尝试下一个。回调应给出确定的判断。
- **边界**。示例回调只阻止新增第 9 个成员，初始社区可能已超过 8 个成员。调整保留社区数量，不能保证全局最优或满足硬容量限制。未提供 `Nets` 时沿用原始 Leiden 结果，回调不会执行。

### 收缩已确定的分组

调用方确定每个入选节点唯一的归属后，可将每组收缩为一个节点，再发现组间社区。若上轮社区重叠，调用方需先确定共享节点的归属。

```go
owner := map[string]string{"a": "X", "b": "X", "c": "Y", "d": "Z"}
ids, links, err := codegraph.ContractCommunities(ctx, owner, []codegraph.CommunityLink{
    {Source: "a", Target: "c", Weight: 4, Confidence: codegraph.Constrained},
    {Source: "c", Target: "a", Weight: 2},
    {Source: "b", Target: "c", Weight: 2},
})
```

`a-c` 的两份证据取较强的 3，另一对 `b-c` 贡献 2，因此 `X-Y` 的权重为 5。组内边、未映射的端点和自环不会生成组间边。结果按 ID 排序，孤立组 `Z` 仍在 `ids` 中。成功后可直接调用 `DiscoverCommunities(ctx, ids, links)`。输出边已经折算过置信度，下一轮无需再折算。
