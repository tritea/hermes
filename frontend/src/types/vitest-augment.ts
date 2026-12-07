// 票 01 的用例按 chai 的习惯给 toContain 传第二个“断言说明”参数（运行时
// 被忽略，只影响失败提示文案）：vitest 生成的 Matchers 类型只收一个参数，
// 且其成员是属性签名，接口合并不允许重载同名属性（TS2300/TS2717）。chai
// 的 Assertion 没有 toContain，这里给它补一个带 message 的方法：vitest 的
// Assertion 会经 VitestAssertion<Chai.Assertion, …> 把这个新成员映射进来，
// 与 JestAssertion 的单参属性共存，双参与单参调用都能通过。
import 'vitest'

declare global {
  namespace Chai {
    interface Assertion {
      toContain<E>(item: E, message?: string): Assertion
    }
  }
}
