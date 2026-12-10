// 多选的值（勾选的权限、端、条件规则）是集合：界面按选项的顺序显示勾选状态，看不出值的顺序。
// 表单里一律存成去重、排序后的数组，默认值和每次勾选都经过这里，"有没有修改"才不受勾选先后和
// 服务端返回顺序的影响（取消再勾回同一项，值和打开时一样）。
export function selection(values: Iterable<string>): string[] {
  return [...new Set(values)].sort();
}

// toggleSelection 勾选（on）或取消 changed 里的值。
export function toggleSelection(values: readonly string[], changed: readonly string[], on: boolean): string[] {
  return selection(on ? [...values, ...changed] : values.filter((v) => !changed.includes(v)));
}
