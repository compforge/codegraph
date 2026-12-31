# Python 从作用域分类到可达定义

分析一个名字时有两个独立问题。它属于哪个作用域？程序执行到这里时，可能读到哪次赋值？
Python 允许在函数体后半段写入一个名字，这次写入会影响前半段的词法解释。

```python
from jobs import run

def submit():
    run()
    run = fallback
```

函数里的 `run` 是局部名。调用时还没有可用的局部值，沿外层作用域找到同名导入会产生一条错误的跨文件调用边。

## SDK 能回答什么

[Python 适配器](../../internal/frontend/python/adapter.go)用 Gopy 解析源码，不导入或执行被分析的模块。
AST 给出函数、赋值目标、模式、调用和语句嵌套。[编译器作用域](../../internal/frontend/python/compiler.go)先读取 future 特性，再调用 `symtable.Build`。
符号表按 AST 节点身份标记代码块，能区分局部名、显式全局名、闭包单元和自由变量。
这些身份只在这次解析内有效。某个条件分支最终是否执行，仍要通过值流分析判断。

## 如何转换为 Semantic IR

| Gopy 提供的事实 | CodeGraph 写入的事实 |
|---|---|
| AST 节点与词法 token | [位置映射](../../internal/frontend/python/positions.go)将规范化缓冲区的偏移还原到原始文档，处理 BOM、CRLF 和末尾补入的换行 |
| 代码块及名字分类 | 对应到 `ir.SymbolTable` 的作用域编号。`global` 指向模块，自由变量指向外层闭包单元，缺少可发布声明的局部存储仍阻断向外查找 |
| 赋值、删除、循环、异常及模式分支 | [结构化控制流](../../internal/frontend/python/flow.go)保留写入和路径，供共享分析判断哪些定义能到达使用点 |
| 导入、属性和调用 | 保存源码范围、所属声明和接收者操作数。模块身份由本轮材料与[模块规则](../../internal/frontend/python/imports.go)确定 |

## 从解码值恢复对象身份

```python
def read(raw):
    data = json.loads(raw)
    user = User(data["id"])
    user.save()
```

`data["id"]` 的值取决于输入。若本轮可见的 `User` 类定义了 `save`，构造表达式和局部赋值仍为
`user.save()` 提供接收者证据。无需推断键对应哪个类，也不能假定解码必定成功。
带返回注解的工厂还可以直接提供类型线索，见[返回类型案例](../../tests/cases/testdata/python/calls/annotated-results/)。

## 如何参与 Pipeline

Python 在 [Prepare](../../internal/frontend/python/adapter.go) 就生成控制流并求到达定义，然后确定模块目标和导出。
模块级赋值会影响对外可见的值，因此这一步发生在共享的 `link exports` 之前。
`Link` 绑定导入与基类。`Bind` 结合名称、分支条件和类型收窄求成员与引用。
`PrepareCalls` 提交接收者操作数，`ResolveModule` 解析调用。

[多继承案例](../../tests/cases/testdata/python/calls/multiple-bases/)中，`Child.entry` 的方法体调用 `self.run()`。
按当前分析规则，两个独立基类都贡献候选，证据为 `inherited_method`，置信度为 `constrained`。
这两条边表达静态候选，不能解读成一次执行会调用两个方法。运行 `make test-cases CASE=python/calls/multiple-bases` 可核对。

## CodeGraph 补充了什么

[当前依赖](../../go.mod)使用 [Gopy 的 9a4bf60 快照](https://github.com/tamnd/gopy/tree/9a4bf6029a50981df0115f5ee8e673167e5bb550)。
源码按字节交给 `parser.ParseBytes` 和 `lexer.FromBytes`。两者使用相同的文件模式，读取 BOM 并处理文件末尾的换行。
上游已经能保留嵌套模式和字符串接收者位置，适配器直接消费这些事实。
CodeGraph 仍负责把位置映射到原文，区分语句分隔符与声明末尾，并将捕获名连接到所属作用域。

例如跨行 docstring 是缩进后的第一个 token 时，Gopy 已经给出正确的起止行列。
若适配器只用 token 的结束位置建立行索引，起始行就可能缺少字节偏移，导致文档注释丢失。
[位置回归](../../internal/frontend/python/compiler_test.go)同时核对起止位置与原始文本。这类错误通过完善转换修复，无需增加 IR 字段或调整 Pass。

排查时先单独运行 Gopy，再核对 [Frontend 测试](../../internal/frontend/python/python_context_test.go)和[控制流测试](../../tests/semantics/python_sdk_flow_test.go)。

| 最小输入 | SDK 应提供的证据 | 在 CodeGraph 中继续检查 |
|---|---|---|
| `case {"k": Box(value=x)}:` | 映射键和子模式一一对应，类关键字和子模式也一一对应 | `x` 绑定到模式中的捕获位置，`value` 不成为局部名 |
| `case (1 \| 2) as n:` | `MatchAs.Pattern` 保留两个选择分支 | 成功分支上的捕获发生在 guard 求值之前 |
| 第三行的 `'item'.strip()` | 字面量、属性和调用的起始行均为 3 | [调用范围](../../internal/frontend/python/compiler_test.go)在原始字节中切出完整表达式 |

若直接解析就丢失子模式，应向 SDK 提供独立复现。若 AST 完整而读取位置找不到捕获，先比较符号表与 IR 的作用域，再检查控制流中的写入顺序。

## 源码位置

[源码位置映射](../../internal/frontend/python/positions.go)用词法单元的字节偏移定位逻辑行，
将 BOM、CRLF 和字符串续行映射回原始文档。函数和类的范围结束于最后一个代码 token，
排除尾部注释和下一条语句前的缩进。这样同一声明的范围可与 CPython AST 直接对照。

## 语言能力与限制

### 模块与导入

Gopy AST 提供函数、类、赋值目标、源码导入和调用。元组和列表解包按名称分别记录声明位置，类体中的赋值目标投影为 Field。
Gopy 符号表区分局部存储、显式全局存储和闭包变量。普通函数局部名称保留词法绑定。
内层函数通过 `Free` 引用外层的 `Cell` 时，两处指向同一份可捕获的存储。
import 指向 Module / Package，from-import 与 alias 可连接已加载声明。
函数内的同名 import 遮蔽外层导入，其他函数仍使用各自可见的[导入项](../compiler/analysis.md#从导入项到使用位置)。显式导入的类可以参与构造与方法绑定。
参数的简单类型注解和单层限定名（例如 `sdk.Client`）在函数定义处绑定。函数体中的同名参数或局部赋值不会改变注解的来源。
对于 `client = sdk.Client()`，适配器记录调用和写入位置，只有本轮快照能唯一绑定到类时，才把调用结果作为实例。
对于 `stream = open_stream()`，若调用唯一指向无装饰器的模块级同步函数，且该函数不是生成器，
其简单返回注解可用于后续 `stream.close()`。在函数定义处解析注解，允许导入别名和单层模块限定名。
赋值仍服从到达定义，返回类型证据最多为 `constrained`。
[Partial Compilation 回归](../../tests/semantics/python_annotation_bindings_test.go)覆盖缺少模块、同名类、补入模块及改写前的副本。

同名导入与简单赋值按[到达定义](../compiler/analysis.md#到达定义)解析。分支内读取本路径的写入，汇合处合并仍可达的候选，
模块转导出读取正常出口的绑定。直接复制函数值时，目标取决于赋值当时的来源。删除或未赋值的路径会阻止确定的导入绑定。
`for` 和 `while` 的回边参与[数据流求解](../compiler/analysis.md#数据流求解)，`break` 跳过循环的 `else`，`continue` 回到下一次迭代。
`try` 的[异常控制流](../compiler/analysis.md#异常控制流)保留各个 `except`、`else` 和 `finally` 的执行顺序。
带类型的 `except` 保留匹配和未匹配两条路径，裸 `except` 接收剩余异常。`except E as e` 在离开处理分支时删除 `e`。
当 `E` 唯一绑定到仓内类时，处理分支中的 `e` 可按该类解析成员。重新赋值使证据失效。元组和未解析的筛选条件不提供单一实例类型。
`except*` 按顺序处理异常子组。后续分支能看到前面分支的写入，`as` 绑定的是子组，不能按单个异常实例解析。
`with` 按顺序求值上下文管理器并绑定 `as` 目标，随后进入语句体。
`match` 按源码顺序测试各个 `case`。模式匹配成功时先绑定捕获，再求值 guard。
离开这些区域时保守处理可能改写的名称。分析器不推断模式穷尽性、动态匹配协议或上下文管理器抑制异常的结果。
见[控制流与捕获回归](../../tests/semantics/python_sdk_flow_test.go)。

Gopy 在文件模式下直接生成映射项、类关键字项和 `|` 分支。[Python 适配器](python.md)使用同一份字节输入提取 AST 和 token，
在构建符号表前保留原始子模式，按源码位置绑定捕获名。
延迟执行的函数体不根据定义位置推断外层写入的先后顺序。
模块作用域里的普通绑定也能用于注解，例如 `T = TypeVar('T')` 经包转导出后，`value: T` 仍指向原声明。
`from . import name` / `from .. import name` 保留相对包锚点，可沿已提供的包 initializer 转导出绑定。

绝对 import 缺少运行时搜索路径证据，即使只有一个本地目标也保持 constrained。
依赖发现、模块绑定和外部依赖判断共用[导入根规则](../../internal/frontend/python/imports.go)。
绝对导入从快照根、最近的 `pyproject.toml` 所在目录及其 `src` 子目录查找。
如果导入方的某级祖先目录与模块首段同名，还会从该目录的父目录查找。
`from jobs import tasks` 同时检查包和子模块的 `.py`、`.pyi` 及两种包初始化文件。
找到候选只证明模块路径可达，具名导出仍由 Compiler 单独绑定。

有项目清单时，[外部依赖判断](../../internal/frontend/python/external.go)只看当前导入方可见的材料。
例如[两个项目的案例](../../tests/cases/testdata/python/imports/project-roots/)中，`app/src/jobs.pyi` 可以提供本地声明，
`other/src/mail/client.py` 不会让 `app` 的 `mail.client` 变成本地导入。
依赖发现可以提出尚未读取的候选，判断归属时只查询本批已接纳的文档。
Frontend 在 Python 单元的有序路径中二分查找目录前缀。即使没有包初始化文件，
`jobs/other/api.pyi` 也足以让缺失的 `jobs.tasks` 保留 `unresolved_import`，直到补入对应模块。
这条证据不创建 Package，见[命名空间组织](../backend/namespaces.md)。

独立脚本的目录可能出现在 Python 搜索路径中。当上述根都未命中，且导入文件所在目录没有
`__init__.py` 或 `__init__.pyi` 时，`from jobs import work` 和 `import jobs as api`
可以指向同目录唯一的 `jobs.py` 或 `jobs.pyi`。此规则只适用于单段绝对模块名，
保留 `constrained` 置信度。同名包、源码与类型桩并存、gitlink 边界或调用方显式指定的
空目标都会阻止这项推断。分批构图补入包初始化文件后，重新判断已有导入和调用。

不执行包初始化或动态搜索路径；星号导入、未起 alias 的多段模块属性及动态属性查找保留未解析事实。

### 词法绑定与调用

对未改写的 `x: T | None` 或 `x: None | T` 参数，`x is not None` 的真分支与 `x is None` 的假分支
可将接收者收窄至签名处的唯一类 `T`。支持反向比较与提前退出。`==`、`!=` 和多类联合不提供这份证据。
见[可空参数与返回注解](../../tests/cases/testdata/python/calls/annotated-results/)。

`if` 和条件表达式中的内建 `isinstance(x, C)` 可以约束分支内的接收者，支持 `not` 和 `return`、`raise` 提前退出。
`x` 可以没有类型注解，`C` 需要解析到唯一类。支持导入别名及单层模块限定名。循环条件在每次测试成功的路径上提供证据。多类元组和自定义谓词不提供该证据。
见[控制流与类型收窄](../compiler/analysis.md#控制流与类型收窄)。

Scope/Binding 区分签名表达式与函数体：参数类型、默认值、返回注解在外层作用域读取，
参数名及函数体局部赋值仅影响函数体。嵌套签名仍受外层函数的真实绑定约束。
普通、带类型、带默认值、仅关键字和可变参数遵循同一区分；字符串注解保持字符串边界。
方法和推导式主体的词法查找跳过类体。推导式最左边的 `for` 在外层环境求值其可迭代对象，
其余子句和结果表达式使用推导式的局部绑定。

推导式的循环变量留在内部，`:=` 的目标绑定到最近的非推导式作用域。
例如 `[(run := local) for item in items]` 出现在函数内时，后面的 `run()` 读取函数局部变量。
只有单一绑定、右侧为具名值且有函数证据时，才沿该赋值产生 `constrained` 调用候选。
生成器表达式仍决定名称归属，但创建生成器不证明赋值已执行。推导式分析不判断迭代次数或循环路径的可达性。

函数与 Lambda 的位置参数默认值从末尾对齐，仅关键字参数的默认值按原槽位配对。
默认值在创建函数时求值，Lambda 函数体里的调用仍保留延迟执行缺口。
函数体内的 `global` 将读写重定向到模块，`nonlocal` 指向最近的外层函数绑定。
先收集作用域内的绑定，再处理指令，允许外层赋值位于内层函数定义之后。
捕获仍指向同一份外层存储。动态重绑定和执行顺序不在这个模型中。
实例首参数、显式类型及局部实例初始化可定位类方法。类构造调用指向 Class。
无装饰器的实例方法中，未标注且未被重新赋值的首个位置参数按所属类推导类型，参数名可以自定。
[传递绑定方法](../../tests/semantics/python_sdk_flow_test.go)时，`submit(worker.run)` 对 `run` 产生 `reads`。
直接调用 `worker.run()` 复用同一次成员选择，依据为 `receiver_binding`，继承的方法仍用 `inherited_method`。
函数形参的具名类型在签名位置绑定，可引用本地类、导入别名或模块别名下的类；缺少该类的源码时保留调用诊断。
接收者未知时仅在同模块按方法名提出候选，运行时 MRO 不在查找模型内。

具名基类复用模块绑定，唯一可证明目标为 exact，绝对导入或多个来源仍为 constrained；
动态基类表达式和缺少目标产生局部诊断。

### 单文件语句事实

`Facts.Statements` 保留语句顺序、作用域和受限表达式词汇。前端据此生成 `StructuredFlow`，调用方仍可读取语句来解析搜索路径。
Python 的 `/` 和 `+` 保留为 `binary_operator`，按源码顺序提供两个操作数。单行字符串的 `Text` 使用解析后的值，路径求值由调用方决定。
参数目标只保留绑定名，默认值独立保留在函数 prelude；注释和普通字符串内部文本不消耗上下文展开预算，
字符串插值仍保留可执行表达式。单文件上下文展开达到数量或深度上限时报告 `context_limit`，
独立提取的声明、导入和结构化控制流仍可用于分析。
import 事实保存绑定名及语句挂靠。结构是语言中立的，当前只有 Python 捕获，未实现的语言为空。
图消费侧读取绑定后的节点与关系。测量边界见 [Python 仓库评测](../verifier/python.md)。
