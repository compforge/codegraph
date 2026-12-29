# 静态分析的边界

图上的一条边需要能指向具体声明。没有边时，先定位哪一步丢失了证据。
同一行代码里，调用目标、返回值的类型和后续成员的声明可以有三个不同的答案。

判断是否停止时，只放弃依赖运行时输入的那一步。已有的声明、读写、函数值和后续构造仍可分别求证。
[各语言的解码例子](frontend/README.md#静态证据和运行时边界)说明这些差异。

## 反序列化与显式 any

```ts
interface User { id: number }

const data = JSON.parse(raw)
data.name = "Ada"
data.save()
const user = data as User
user.id
```

TypeScript 标准库把 `JSON.parse` 的返回值声明为 `any`。参数的静态类型 `string` 无法证明
运行时对象具有哪些字段。即使某个字段名在仓内只出现过一次，也无法据此确认声明身份。

| 使用位置 | 可以确认的事实 | CodeGraph 的处理 |
|---|---|---|
| `JSON.parse(raw)` | 检查器能定位所选签名 | 依据声明判断来源，同名局部对象按自身签名处理 |
| `data.name` | 接收者仍是显式返回的 `any` | 记录写入位置和 `dynamic_reference`，不猜测字段目标 |
| `data.save()` | 成员调用没有静态目标 | 记录一次 `dynamic_call`，调用覆盖被调成员的诊断 |
| `user.id` | 断言提供了静态声明 | 按 `User.id` 进行成员绑定。断言本身不验证运行时数据 |

语言适配器检查使用点的类型，沿同一文件中较早的 `const` 初始化、成员访问等追溯到显式
`any` 注解、断言或返回签名。可变变量的初始值无法单独证明后续读取的来源。

对于 `const read = (raw: string) => JSON.parse(raw)`，checker 推断出 `read` 的返回类型为 `any`。
适配器核对调用实参，并从 checker 选中的实现追踪唯一的返回表达式。这样 `read(raw).title`
仍可追溯到解码签名，指向 `read` 的调用边也会保留。递归环、多个返回语句或缺失声明不能提供这项证据。
`for (const item of data.rows)` 中，若 `data.rows` 自身可追溯到显式 `any`，`item` 的动态访问也有同一来源。
仅凭数组元素被推断成 `any` 不足以作出该判断。
语义 IR 仅在相应成员位置记录动态证据。绑定优先保留已有目标，剩余动态访问带有
`Reason=dynamic_receiver`。类型守卫或有类型的解码器恢复具体类型后，后续访问重新参与正常绑定。

回归用例见[读写、调用和断言](../tests/cases/testdata/typescript/diagnostics/dynamic-receiver/)、
[别名与同名对象](../internal/frontend/ecmascript/tsprogram/dynamic_test.go)
[类型守卫及缺失模块](../tests/semantics/diagnostics_test.go)和[解码后的赋值及索引](../tests/semantics/semantic_environment_test.go)。

## 能接受任意值的类型

判断依据是语言允许对这个值执行什么操作。下表对比语言语义，实际接入范围见[语言能力](frontend/README.md)。

| 类型 | 访问成员时的静态约束 | 能帮助恢复目标的证据 |
|---|---|---|
| TypeScript `any` | 允许直接访问任意成员 | 类型守卫、显式类型或带返回类型的校验函数 |
| TypeScript `unknown` | 直接读取任意字段会触发类型错误 | 控制流收窄或类型断言 |
| Go `any` / `interface{}` | 空接口的方法集为空 | 类型断言、type switch 或具有具体方法的接口 |
| Java `Object` | 可调用静态类型已声明的成员，如 `toString()` | 模式匹配或向下转型 |

类型能接受的值域和成员的绑定方式是两个独立问题。只凭类型名称或宽泛的值域，无法判定动态访问。

## 第三方接口与仓内实现

同一份第三方接口可以由依赖库或仓内代码实现。以库里声明的
`type Client = Record<"send", (data: string) => void>` 为例。

```ts
import { connect, type Client } from "transport"

function remote(): Client { return connect() }
function local(): Client { return { send: save } }

remote().send("one")
local().send("two")
```

`remote` 和 `local` 都是仓内函数。前者转发库的返回值，若库声明能证明 `send` 的调用签名，
这次成员调用可归为外部来源。后者自行构造对象，返回类型只约束形状。
分析器仍要追踪 `save` 的仓内绑定，证据不足时保留诊断。
同样，若调用方把 `client.send` 替换为仓内函数，后续调用应优先使用可达写入。

见[语言规则](frontend/typescript.md#声明环境)和[函数属性与写入用例](../semantics/typescript/tsgo/callable_property_test.go)。

## 动态导入和回调

- `import(path)` 的路径取决于运行时参数。无法提取静态路径时保留 `dynamic_specifier`。
  路径已知但模块未加载时，检查传入的 Document、组件清单和声明材料。
- `cb()` 可以有明确的函数签名，函数体仍由调用方提供。若现有参数流能找到具体实现，
  使用该目标。否则检查被调表达式的绑定原因。没有更具体失败原因的动态调用归入 `dynamic`。
- `x.start()` 即使产生 `dynamic_call`，当原因是 `receiver_type_unknown` 时仍归入 `unknown`。
  缺失依赖、检查器错误恢复和隐式 `any` 都可能导致类型证据缺失。

见[导入和调用分类用例](../tests/semantics/diagnostics_test.go)及[诊断分类契约](analysis.md#诊断分类)。
诊断分类描述本次构建掌握的证据，补充材料后可能改变。

## 补充案例

从一个最小使用位置出发，写明可见声明、依赖运行时的信息、当前处理及恢复静态绑定的条件。
同时保留一个证据充分的对照用例。若声明已在材料中且可沿静态规则定位，
应检查[前端提取](frontend/README.md)和[语义分析](compiler/analysis.md)在哪一步丢失了事实。
