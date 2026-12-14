# 查询 Graph

所有查询读取一次成功发布的快照。需要其他材料时，先通过 [Builder 补料](build.md#异步构建与补料)，
再从新结果查询。语义依赖和原生关系的区别见[三层图模型](graph.md)。

## 查询三层图

`SymbolGraph`、`DocumentGraph` 和 `DirectoryGraph` 共用 `ProjectionOptions`。
传入空配置可读取预算内的本层全部直接关系。每个入口返回独立结果，节点 ID 可交给 `g.Node`
读取名称、声明位置和标签。筛选端点时直接读取对应节点的出边索引。

例如要了解两个文件是否通过已加载的第三个文件产生调用依赖，可以把两个文件指定为端点。

```go
view, err := g.DocumentGraph(ctx, codegraph.ProjectionOptions{
    Endpoints: []string{codegraph.DocumentID("api.go"), codegraph.DocumentID("store.go")},
    SourceKinds: []codegraph.RelationKind{codegraph.Calls},
    MaxHops: 2,
})
if err != nil { return err }
for _, edge := range view.Edges {
    for _, path := range edge.Paths {
        fmt.Println(edge.Source, edge.Kind, edge.Target, len(path), path[0].Location)
    }
}
```

- `Endpoints` 省略时选择当前层全部节点，显式空切片返回空图。未知 ID 或层次不符返回错误。
  孤立节点保留。查询只遍历当前快照已发布的材料，不会加载额外文件。
- `SourceKinds` 按原图的 RelationKind 筛选证据。省略时包含该视图支持的全部关系。
  直接依赖取自 `IsDependency()`，符号层限声明之间的依赖。原生结构边只在两端都属于本层时保留。
  例如 Document 指向 Directory 的链接仍可在原图查询。跨层归属、链接和包含关系不参与多跳推导。
- `MaxHops` 默认一跳。每条路径沿原始有向依赖前进，只穿过未选中端点所对应的声明，
  遇到选定端点即停止。若 `A.f → B.g` 和 `B.h → C.k` 缺少中间连接，选择 A、C 不会得到两跳路径。
  Symbol 保留递归，文件和目录视图省略同一节点内部的依赖。目录取文件的直接父目录，独立于语言 namespace。
- 按起点、终点和关系类型聚合，同一对目录可以同时有父子关系和代码依赖。
  `Paths` 按跳数、原始关系 ID 排序，每条路径保留各步的位置、置信度和 Evidence。修改结果不影响原图。
- 受 `QueryTimeout`、`MaxQueryHops`、`MaxResultRows`（按证据路径计）和 `MaxResultBytes` 约束。
  超出跳数、路径数量或字节预算返回 `ErrQueryBudget`，失败不返回部分图。

### 路径为什么要回到原始声明

如果 `api.go` 调用 `middle.go` 中的 `Forward`，而 `Forward` 调用 `store.go` 中的 `Save`，
在上例中会得到一条两跳路径。若调用 `Save` 的是 `middle.go` 中另一个无关函数，文件间两条
直接依赖仍成立，查询不会把它们拼成一条调用路径。中间声明之间真实存在的文件内调用也占一跳。

## 从种子发现依赖邻域

`SymbolNeighborhood`、`DocumentNeighborhood` 和 `DirectoryNeighborhood` 从种子出发查找邻居。
Symbol 是代码依赖的基本粒度。查询文件或目录时，返回的端点使用相应层次的 ID，路径仍保留每一步的原始关系。

例如给定一个已定位到的变更函数，找两跳内依赖它的文件：

```go
view, err := g.DocumentNeighborhood(ctx, codegraph.NeighborhoodOptions{
    Seeds: []string{changed.ID},
    Direction: codegraph.Dependents,
    SourceKinds: []codegraph.RelationKind{codegraph.Calls},
    MaxHops: 2,
})
if err != nil { return err }
for _, edge := range view.Edges {
    fmt.Println(edge.Source, "depends on", edge.Target, edge.Paths)
}
```

- `Seeds` 接受当前层的节点 ID。文件和目录查询也接受 Symbol ID，从具体声明开始遍历。
  文件或目录作为种子会查看它的跨文件或跨目录依赖。同一文件或目录同时作为种子传入时，以该层种子为准。
  空种子返回空图，未知 ID 返回错误，孤立种子保留。
- 默认查种子所依赖的对象。`Dependents` 沿入边查依赖种子的对象，结果中的每条边与证据路径仍按依赖方向排列。
  可以按原始关系类型选调用、读写、类型依赖、继承、实现或覆写。目录父子、文件链接和词法归属可通过三层图的端点查询读取。
- `MaxHops` 默认一跳，按原始关系计数。同文件调用也消耗一跳。路径到达一个已发现的节点后仍可继续，
  文件或目录结果可以为同一对端点保留不同的声明路径。跳数上限限制遍历深度，查询超时或结果预算用尽时返回错误。
- 查询只使用当前快照。通过 `g.Report()` 查看构图覆盖范围和诊断。需要扩充快照时，先准备候选材料并构图。
  消费方可以将这些路径用作 diff impact 或分组证据。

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

此视图覆盖 Graph 已保留的声明，不等于完整 AST。缺失声明仍由 BuildReport 的覆盖诊断说明；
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
沿 `aliases` 可继续导航。声明依赖查询使用 Calls / Reads / Writes / UsesType / Captures / UsesResource，
不会把 occurrence 绑定重复计入 Calls。具体词表与迁移说明见 [Kind 与 lowering](kinds.md)。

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
`RETURN n` 与直接节点访问返回相同文本和位置。具体声明覆盖见 [语言能力](languages.md)。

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
[语言能力](languages.md#声明文档)。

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

Query 首次调用时建立索引，接受参数化、只读 Cypher，返回 Node、Relation、Path 或普通 Go 值。
索引建立失败或取消可重试，已经发布的类型化图仍可用。
不允许写操作和过程调用；变长路径必须有明确上限。例如查询两跳以内、每条边都有 exact 证据的调用路径：

```cypher
MATCH p = (a {id: $nodeID})-[:calls*1..2]->(target)
WHERE all(r IN relationships(p) WHERE r.confidence = 'exact')
RETURN target, p, [r IN relationships(p) | r.line] AS lines
```

使用 n.id / r.id 读取源码侧身份；Cypher 的 id(n) 是图引擎内部标识。
Path 的节点顺序表示遍历方向，关系保留存储方向。返回值与底层图隔离，可以由调用方独立使用。
普通值包括 string、int64、float64、bool、null、list 和 map，其他 Cypher 专有值返回错误。

图存储采用有向多重图，按独立 edge handle 保存每次关系发生；公开查询只读，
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
| Relation | id、kind、source、target、confidence、bases、evidenceData 及发生位置 |

Node.Kind 对应具体标签。完整类别见 [NodeKind](../model.go)，某语言实际支持的类别见 Capabilities。
复杂结构提供便于筛选的属性与完整 JSON，返回实体时还原为结构化值。

Relation.Evidence 保存各条 Basis、Confidence 和可选支撑位置；r.bases 用于过滤推导规则，
r.evidenceData 返回完整 JSON，RETURN r 返回结构化证据。例如：

```cypher
MATCH ()-[r:contains]->()
WHERE 'receiver_declaration' IN r.bases
RETURN r
```

`Relation.Confidence` 由 `Evidence[].Confidence` 推导，取独立证据中的最高档；
证据自身的必要推导链取最低档，候选或证据数量增加不会升级。四档从高到低为
`exact`、`scoped`、`name_only`、`heuristic`，不使用字符串大小判断强弱。
Go 调用方可用 `r.Confidence.AtLeast(Scoped)`；Cypher 显式列出所需档位：

```cypher
MATCH ()-[r:calls]->()
WHERE r.confidence IN ['exact', 'scoped']
RETURN r
```

Relation、Path、Subgraph 与 `r.confidence` 都保留同一派生值，`r.evidenceData` 保留完整证据。
关系发生与依据的区别见 [关系与证据](relations.md#relation-与-evidence)。

### 意图标记

```go
// +spec=`Calls must preserve source locations`
// +case:id=parallel,expect=`Preserve both call sites`
// +rule=`Do not merge relations by endpoints`
// +link=docs/relations.md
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
规则、支持范围和自定义 API 示例见 [资源引用](resources.md)。
