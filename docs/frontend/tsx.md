# TSX 从 JSX 语法到源码依赖

一个标签可以同时包含组件引用和参数求值。下面的例子能区分两者。

```tsx
// badge.ts
export function Badge(p: { title: string }) { return null }
export function label() { return "ok" }

// page.tsx
import { Badge, label } from "./badge"
export function Page() { return <Badge title={label()} /> }
```

用这两份文档在 `O2` 下构图，`Page` 读取 `Badge`，并调用 `label`。
前者对应标签上的名字，后者有源码中明确写出的调用表达式。仅凭这段代码无法确认渲染器何时、以什么方式执行组件。

## SDK 如何选择语法

[文件注册](../../internal/frontend/registry.go)把 `.tsx` 标记为 `tsx`，把 `.jsx` 交给 [JavaScript](javascript.md)。
二者与 [TypeScript](typescript.md) 共用编译单元，脚本种类仍按文件路径选择。
例如泛型箭头函数的尖括号也可能被当成 JSX 的开始，`const id = <T,>(x: T) => x` 用逗号明确类型参数列表。

[单文件提取器](../../internal/frontend/ecmascript/adapter.go)优先采用 TSX 解析结果。
如果 TSX 解析有语法诊断且时间预算尚有剩余，适配器会尝试普通 TS 语法，只有整份文件解析成功才采用备选树。
这是局部输入的接纳策略。文档身份、原始字节和项目 checker 的文件路径保持不变。

## 如何转换为 Semantic IR

[引用提取](../../internal/frontend/ecmascript/extract.go)分别记录标签标识符、属性表达式中的标识符及调用范围。
`Badge` 的读取和 `label()` 的调用都由 `Page` 拥有。两处使用各有位置和目标，后端可以将它们汇总到同一对文档，同时保留两份证据。
SDK 的 JSX 编译设置供语义检查使用，CodeGraph 不靠编译生成的运行时辅助调用补边。

## 动态属性与组件身份

```tsx
function read(raw: string) {
  const data = JSON.parse(raw)
  return <Badge title={data.title} />
}
```

沿用上面的 `Badge` 声明。`data.title` 可以缺少静态字段目标，标签上的 `Badge` 仍然有明确的读取目标。
属性期望接收字符串，也不能用它反推输入对象有一个仓内的 `title` 声明。渲染器是否执行组件由运行时决定。

## 如何参与 Pipeline

[项目宿主](../../internal/frontend/ecmascript/tsprogram/program.go)在同一虚拟文件系统中提供 `.ts` 和 `.tsx` 源码。
[ECMAScript 计划](../../internal/frontend/ecmascript/adapter.go)在 `Prepare` 提交模块和导出，在 `Link` 绑定导入与基类。
`Bind` 分别为读取和被调用名称求证，`PrepareCalls` 和后续分派只处理已经提取的调用。
标签属性中的显式调用也沿用这条路径。

## 验证与维护

运行 `make test-cases CASE=typescript/calls/tsx-inheritance`。
[该案例](../../tests/cases/testdata/typescript/calls/tsx-inheritance/)验证 `.tsx` 中的 `this.run()` 沿继承链指向 `Base.run`。
对于标签本身，先用上面的双文件样例分别检查 `reads` 和 `calls`，再对照 SDK 选中的符号及导入路径。
如果内嵌表达式能解析但位置没有提交给绑定阶段，应修正适配。如果缺少 JSX 声明环境，先核对调用方提供的材料。
渲染器的调度语义需要额外契约，不能从标签名推导。

## 与 TypeScript 共享的规则

TSX 使用同一套[模块绑定](javascript.md#模块绑定)、[声明环境](typescript.md#声明环境)和[成员选择与调用证据](typescript.md#成员选择与调用证据)。检查 JSX 特有的使用位置时，先区分标签与内嵌表达式，再沿共享规则查找声明。
