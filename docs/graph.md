# Graph 与三个观察层次

一次成功构建发布一个只读 Graph，包含同一快照的代码事实和三个层次的直接关系索引。
Symbol Graph 保留最细粒度的声明和代码依赖。同一份依赖证据可聚合为 Document Graph 和 Directory Graph，
分别回答文件之间和目录之间的关系。文件链接和目录归属也可在各自的层次查询。
全仓材料和局部材料共用这个模型。材料覆盖范围决定能证明哪些关系，层次决定用什么对象表达端点。

```text
Symbol Graph       Entry ──calls──▶ Work
                    │                │
Document Graph   api.go ──depends_on──▶ lib/work.go
                    │                       │
Directory Graph     . ────depends_on──────▶ lib
```

## 结构投影与社区发现

固定快照、材料归属和目录层级后，结构投影由已发布的证据确定。上例中，`Work` 的声明位于
`lib/work.go`，把依赖端点投影到直接父目录就得到 `lib`。投影会合并同一对端点的证据，
仍可沿原始关系核对具体声明。

[社区发现](query.md#从选定关系发现社区)回答哪些节点或关系适合归到一起。它在调用方选定的子图上运行，
结果独立于构建时发布的三层索引。这里要区分两个问题。

- **同一张图可以有多种合理结果。** 选用不同的算法、阈值或偏好，可能得到不同的分组。固定输入、算法、参数和确定性的策略时，调换节点和边的输入顺序不影响结果。
- **同一次发现可以有重叠。** 例如 `Work` 同时参与两个调用链。按边分组时，这两个调用链可以分属不同社区，`Work` 同时属于两组。它的文件和目录归属保持不变。

## 节点与关系

三层共享只读 [Cypher 查询](query.md#查询三层图)。各层索引确定直接关系，调用方选择遍历的关系与路径长度。
`depends_on` 只连接文件对或目录对。Symbol 路径保留每一步的具体关系。

| 层级 | 节点类型 | 关系类型 | 直接关系 |
|---|---|---|---|
| Symbol | `SymbolKind`，与 `Find` 一致的声明 | `SymbolRelationKind` | 直接调用、读写、类型使用、捕获、继承、实现、覆写、成员和词法嵌套 |
| Document | `DocumentKind`，普通文件、symlink、gitlink | `DocumentRelationKind` | 跨文件依赖 `DocumentDependsOn`、文件链接 `DocumentLinksTo` |
| Directory | `DirectoryKind`，已发布目录 | `DirectoryRelationKind` | 跨目录依赖 `DirectoryDependsOn`、子目录到直接父目录的 `DirectoryInDirectory` |


三个层次使用[独立的枚举](../pkg/levels.go)，节点沿用 Graph 的 ID。Symbol 取可定位的声明，
保留函数、类型和成员等具体类别。导入项、使用位置和没有唯一源码位置的合成组织节点可从原图读取。
Document 按材料身份区分普通文件、符号链接和 gitlink，材料分类仍读 Tags。
Directory 取已提供材料的祖先目录，根目录为 `.`。包和模块的语言含义见[命名空间](namespaces.md)。

## 直接关系如何形成

1. CodeGraph 在[准入](admission.md)之后登记各层节点，保留孤立节点。原图的 Node 和 Relation
   是共同事实来源。端点未发布时，不从名字、相邻目录或其他版本补出节点。
2. Symbol Graph 记录声明间的直接依赖与包含关系，保留自递归。Document Graph 依据声明的
   源码位置或已有 Document 端点，聚合跨文件的语义依赖。文件顶层调用、导入别名和资源引用
   可以提供文件关系证据，即使它们没有两个声明端点。
3. Directory Graph 沿已发布的 `in_directory` 找到文件的直接父目录，聚合跨目录的文件依赖。
   同一文件或目录内部的依赖保留在更细的层次。目录依赖不自动传播到所有祖先。

每层按源 ID、目标 ID 和关系类型分组，索引保存原始 Relation ID。两次调用可以共同支撑一条
文件依赖，每次调用的位置、置信度与 Evidence 仍可分别追溯。原始词表见 [Kind 与 lowering](kinds.md)，
证据合并与精度规则见[关系与证据](relations.md)。

## 原生关系和聚合关系

文件符号链接 `links_to` 和目录父子关系 `in_directory` 直接来自材料结构。它们只在两端都属于
同一层时进入该层。指向目录的文件链接、文件到父目录的归属仍可在原图查询。
同一对子目录和父目录可以同时存在 `in_directory` 和 `depends_on`，分别回答归属和依赖问题。

直接关系在[构图](build.md)时建立，路径由[查询](query.md)按端点和跳数计算。
文件依赖的可达性不能单独证明函数之间存在连续调用链。
