import { useQuery } from "@tanstack/react-query";

import type { ChecklistOption, Option } from "@/components/form/fields";

import { billingDefinitionsQuery, type Definitions } from "../queries";

type Definition = Definitions["eligibility_rules"][number];

const emptyDefinitions: Definitions = { levels: [], eligibility_rules: [], platforms: [], os: [] };

// staleLabel 是保存过、但开发后来不再登记的名字：照样显示出来，让管理员知道要重新选。
export const staleLabel = (name: string) => `已停用（${name}）`;

// missing 是某类还没有可选项时的提示：可选项是产品里已经做好的能力，在「业务能力」页能看到全部，需要新的在那里复制
// 说明发给开发。
export const missing = (what: string) => `暂无可选的${what}。产品已有的能力见「系统 › 业务能力」，需要新的可以在那里复制说明发给开发。`;

// noneToChoose 是不选也行的一类没有可选项时的提示：不选就是不限，不用先找开发；需要按它限定时才去「业务能力」页。
export const noneToChoose = (what: string) => `暂无可选的${what}，不限。需要按${what}限定时，可以在「系统 › 业务能力」复制说明发给开发。`;

const toOption = (d: Definition): Option => ({ value: d.name, label: d.title });

// withCurrent 把当前值补进选项：已保存的值后来不再登记时，下拉框里仍显示它（标为已停用），而不是变成空白。
export function withCurrent(options: readonly Option[], current: string | undefined): Option[] {
  if (!current || options.some((o) => o.value === current)) return [...options];
  return [...options, { value: current, label: staleLabel(current) }];
}

// only 是只有一个可选项时的那一个，否则为空：开发只登记了一个级别时，表单直接选上，不让管理员多点一次。
export const only = (options: readonly Option[]) => (options.length === 1 ? options[0].value : "");

// useDefinitions 是开发登记的会员级别和名字：xxxOptions 给表单选择，xxxTitle 把保存的值换成名称。还没取到时原样显示，
// 取到了却找不到时显示"已停用（名字）"。
export function useDefinitions() {
  const { data } = useQuery(billingDefinitionsQuery());
  const d = data ?? emptyDefinitions;
  const titleIn = (items: readonly Definition[], name: string) =>
    items.find((v) => v.name === name)?.title ?? (data ? staleLabel(name) : name);
  // 业务减少了级别时，已有的高级别按最高登记的级别对待（与服务端一致）。
  const top = d.levels.at(-1);
  const levelTitle = (level: number) => {
    if (level <= 0) return "不是会员";
    return d.levels.find((l) => l.level === level)?.title ?? (top && level > top.level ? top.title : `第 ${level} 级`);
  };
  return {
    loaded: data !== undefined,
    // levelOptions 是会员级别，从低到高，值是级别数字的字符串（表单里的数字都是字符串）。
    levelOptions: d.levels.map((l): Option => ({ value: String(l.level), label: l.title })),
    ruleOptions: d.eligibility_rules.map((r): ChecklistOption => ({ value: r.name, label: r.title, description: r.description })),
    // 端、小程序所在系统：条件里只能从中选。
    platformOptions: d.platforms.map(toOption),
    osOptions: d.os.map(toOption),
    ruleTitle: (name: string) => titleIn(d.eligibility_rules, name),
    platformTitle: (name: string) => titleIn(d.platforms, name),
    osTitle: (name: string) => titleIn(d.os, name),
    levelTitle,
  };
}

export type DefinitionsView = ReturnType<typeof useDefinitions>;
