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

[Python 适配器](../internal/language/adapters/python/adapter.go)用 Gopy 解析源码，不导入或执行被分析的模块。
AST 给出函数、赋值目标、模式、调用和语句嵌套。[编译器作用域](../internal/language/adapters/python/compiler.go)先读取 future 特性，再调用 `symtable.Build`。
符号表按 AST 节点身份标记代码块，能区分局部名、显式全局名、闭包单元和自由变量。
这些身份只在这次解析内有效。某个条件分支最终是否执行，仍要通过值流分析判断。

## 如何转换为 Compiler IR

| Gopy 提供的事实 | CodeGraph 写入的事实 |
|---|---|
| AST 节点与词法 token | [位置映射](../internal/language/adapters/python/positions.go)将规范化缓冲区的偏移还原到原始文档，处理 BOM、CRLF 和末尾补入的换行 |
| 代码块及名字分类 | 对应到 `ir.SymbolTable` 的作用域编号。`global` 指向模块，自由变量指向外层闭包单元，缺少可发布声明的局部存储仍阻断向外查找 |
| 赋值、删除、循环、异常及模式分支 | [结构化控制流](../internal/language/adapters/python/flow.go)保留写入和路径，供共享分析判断哪些定义能到达使用点 |
| 导入、属性和调用 | 保存源码范围、所属声明和接收者操作数。模块身份由本轮材料与[模块规则](../internal/language/adapters/python/imports.go)确定 |

## 如何参与 Pipeline

Python 在 [Prepare](../internal/language/adapters/python/adapter.go) 就生成控制流并求到达定义，然后确定模块目标和导出。
模块级赋值会影响对外可见的值，因此这一步发生在共享的 `link exports` 之前。
`Link` 绑定导入与基类。`Bind` 结合名称、分支条件和类型收窄求成员与引用。
`PrepareCalls` 提交接收者操作数，`ResolveModule` 解析调用。

[多继承案例](../tests/cases/testdata/python/calls/multiple-bases/)中，`Child.entry` 的方法体调用 `self.run()`。
按当前分析规则，两个独立基类都贡献候选，证据为 `inherited_method`，置信度为 `constrained`。
这两条边表达静态候选，不能解读成一次执行会调用两个方法。运行 `make test-cases CASE=python/calls/multiple-bases` 可核对。

## CodeGraph 补充了什么

[当前依赖](../go.mod)使用 [Gopy 的 9a4bf60 快照](https://github.com/tamnd/gopy/tree/9a4bf6029a50981df0115f5ee8e673167e5bb550)。
源码按字节交给 `parser.ParseBytes` 和 `lexer.FromBytes`。两者使用相同的文件模式，读取 BOM 并处理文件末尾的换行。
上游已经能保留嵌套模式和字符串接收者位置，适配器直接消费这些事实。
CodeGraph 仍负责把位置映射到原文，区分语句分隔符与声明末尾，并将捕获名连接到所属作用域。

例如跨行 docstring 是缩进后的第一个 token 时，Gopy 已经给出正确的起止行列。
若适配器只用 token 的结束位置建立行索引，起始行就可能缺少字节偏移，导致文档注释丢失。
[位置回归](../internal/language/adapters/python/compiler_test.go)同时核对起止位置与原始文本。这类错误通过完善转换修复，无需增加 IR 字段或调整 Pass。

排查时先单独运行 Gopy，再核对 [Frontend 测试](../internal/language/adapters/python/python_context_test.go)和[控制流测试](../tests/semantics/python_sdk_flow_test.go)。

| 最小输入 | SDK 应提供的证据 | 在 CodeGraph 中继续检查 |
|---|---|---|
| `case {"k": Box(value=x)}:` | 映射键和子模式一一对应，类关键字和子模式也一一对应 | `x` 绑定到模式中的捕获位置，`value` 不成为局部名 |
| `case (1 \| 2) as n:` | `MatchAs.Pattern` 保留两个选择分支 | 成功分支上的捕获发生在 guard 求值之前 |
| 第三行的 `'item'.strip()` | 字面量、属性和调用的起始行均为 3 | [调用范围](../internal/language/adapters/python/compiler_test.go)在原始字节中切出完整表达式 |

若直接解析就丢失子模式，应向 SDK 提供独立复现。若 AST 完整而读取位置找不到捕获，先比较符号表与 IR 的作用域，再检查控制流中的写入顺序。
