import type { ReactNode } from "react";

import type { components } from "@/api/schema";
import { FieldTitle, useFieldContext } from "@/components/form/fields";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Field, FieldContent, FieldDescription, FieldError, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { selection, toggleSelection } from "@/lib/selection";

import { type DefinitionsView, missing, noneToChoose, only, staleLabel, useDefinitions, withCurrent } from "./definitions";

// 上架项的可见范围、商品的购买资格和试用、优惠共用同一种条件（后端 domain.Conditions），各处只允许其中一部分：
// client 是端、小程序所在系统、版本，tier 是最低会员级别，rules 是开发添加的条件。表单、显示都经过这里。

type Conditions = components["schemas"]["BillingConditions"];
export type ConditionPart = "client" | "tier" | "rules";

// ConditionsValue 是表单里的条件：输入框里的值都是字符串，提交时由 schema 转换。
export type ConditionsValue = {
  platforms: string[];
  os: string[];
  min_version: string;
  max_version: string;
  min_tier?: { group: string; min_tier_level: string };
  rules: string[];
};

export function conditionsValue(c?: Conditions): ConditionsValue {
  return {
    platforms: selection(c?.platforms ?? []),
    os: selection(c?.os ?? []),
    min_version: c?.min_version ?? "",
    max_version: c?.max_version ?? "",
    min_tier: c?.min_tier ? { group: c.min_tier.group, min_tier_level: String(c.min_tier.min_tier_level) } : undefined,
    rules: selection(c?.rules ?? []),
  };
}

// conditionsText 是条件的白话说法，空的项不写；全部为空时是 none（如“所有用户”）。
export function conditionsText(c: Conditions | undefined, defs: DefinitionsView, none = "所有用户"): string {
  if (!c) return none;
  const parts: string[] = [];
  if (c.platforms?.length) parts.push(c.platforms.map(defs.platformTitle).join("、"));
  if (c.os?.length) parts.push(`系统 ${c.os.map(defs.osTitle).join("、")}`);
  if (c.min_version && c.max_version) parts.push(`版本 ${c.min_version}–${c.max_version}`);
  else if (c.min_version) parts.push(`版本 ≥ ${c.min_version}`);
  else if (c.max_version) parts.push(`版本 ≤ ${c.max_version}`);
  if (c.min_tier) parts.push(`${defs.tierText(c.min_tier.group, c.min_tier.min_tier_level)}及以上`);
  if (c.rules?.length) parts.push(c.rules.map(defs.ruleTitle).join("、"));
  return parts.length ? parts.join("；") : none;
}

const partTips: Record<ConditionPart, string> = {
  client: "按用户所在的端、小程序所在系统和 App 版本限定，不选不限。端由客户端上报，只决定展示，不是安全限制。",
  tier: "只有当前会员级别不低于这一级的用户满足，更高的级别也满足。",
  rules: "由开发添加的条件，例如“注册 7 天内的新用户”。勾选多个时要同时满足，都不勾表示不限。",
};

// ConditionsField 编辑一组条件（parts 决定显示哪几项），值是 ConditionsValue，放在 form.AppField 里用。
export function ConditionsField({ label, tip, parts }: { label: string; tip?: ReactNode; parts: readonly ConditionPart[] }) {
  const field = useFieldContext<ConditionsValue>();
  const defs = useDefinitions();
  const v = field.state.value;
  const set = (next: Partial<ConditionsValue>) => field.handleChange({ ...v, ...next });
  const id = field.name;
  const invalid = field.state.meta.isTouched && field.state.meta.errors.length > 0;
  return (
    <div className="space-y-4 rounded-lg border p-4">
      <FieldTitle label={label} tip={tip} />
      {parts.includes("client") && (
        <>
          <Checks
            id={`${id}-platforms`}
            label="端"
            tip={partTips.client}
            options={defs.platformOptions}
            values={v.platforms}
            onChange={(platforms) => set({ platforms })}
            empty={defs.loaded ? noneToChoose("端") : "加载中…"}
            inline
          />
          <Checks
            id={`${id}-os`}
            label="小程序所在系统"
            tip="只对小程序、小游戏有用：它们运行在哪个手机系统上。App 和网页不用选。"
            options={defs.osOptions}
            values={v.os}
            onChange={(os) => set({ os })}
            empty={defs.loaded ? noneToChoose("系统") : "加载中…"}
            inline
          />
          <div className="grid gap-4 @md:grid-cols-2">
            <Field>
              <FieldTitle
                label="最低版本"
                tip="只给这个版本范围内的 App、小程序用。网页没有版本号，设置了版本范围后网页端不满足。"
                htmlFor={`${id}-min`}
              />
              <Input
                id={`${id}-min`}
                value={v.min_version}
                placeholder="不限，如 2.0.0"
                onChange={(e) => set({ min_version: e.target.value })}
              />
            </Field>
            <Field>
              <FieldTitle label="最高版本" htmlFor={`${id}-max`} />
              <Input id={`${id}-max`} value={v.max_version} placeholder="不限" onChange={(e) => set({ max_version: e.target.value })} />
            </Field>
          </div>
        </>
      )}
      {parts.includes("tier") && <TierPicker id={id} value={v.min_tier} defs={defs} onChange={(min_tier) => set({ min_tier })} />}
      {parts.includes("rules") && (
        <Checks
          id={`${id}-rules`}
          label="条件"
          tip={partTips.rules}
          options={defs.ruleOptions}
          values={v.rules}
          onChange={(rules) => set({ rules })}
          empty={defs.loaded ? noneToChoose("条件") : "加载中…"}
        />
      )}
      {invalid && <FieldError errors={field.state.meta.errors.map((e) => (typeof e === "string" ? { message: e } : e))} />}
    </div>
  );
}

function Checks({
  id,
  label,
  tip,
  options,
  values,
  onChange,
  empty,
  inline,
}: {
  id: string;
  label: string;
  tip: string;
  options: readonly { value: string; label: string; description?: string }[];
  values: string[];
  onChange: (values: string[]) => void;
  empty: string;
  inline?: boolean;
}) {
  const stale = values.filter((x) => !options.some((o) => o.value === x)).map((x) => ({ value: x, label: staleLabel(x) }));
  const items: readonly { value: string; label: string; description?: string }[] = [...options, ...stale];
  return (
    <Field>
      <FieldTitle label={label} tip={tip} />
      {items.length === 0 ? (
        <p className="text-sm text-muted-foreground">{empty}</p>
      ) : (
        <div className={inline ? "flex flex-wrap gap-x-6 gap-y-3" : "flex flex-col gap-3"}>
          {items.map((o) => {
            const key = `${id}-${o.value}`;
            return (
              <Field key={o.value} orientation="horizontal">
                <Checkbox
                  id={key}
                  checked={values.includes(o.value)}
                  onCheckedChange={(checked) => onChange(toggleSelection(values, [o.value], checked))}
                />
                <FieldContent>
                  <FieldLabel htmlFor={key}>{o.label}</FieldLabel>
                  {o.description && <FieldDescription>{o.description}</FieldDescription>}
                </FieldContent>
              </Field>
            );
          })}
        </div>
      )}
    </Field>
  );
}

function Choose({
  id,
  options,
  value,
  placeholder,
  onChange,
}: {
  id: string;
  options: readonly { value: string; label: string }[];
  value: string;
  placeholder: string;
  onChange: (v: string) => void;
}) {
  return (
    <Select items={[...options]} value={value || null} onValueChange={(x) => onChange(x ?? "")}>
      <SelectTrigger id={id} className="w-full">
        <SelectValue placeholder={placeholder} />
      </SelectTrigger>
      <SelectContent>
        {options.map((o) => (
          <SelectItem key={o.value} value={o.value}>
            {o.label}
          </SelectItem>
        ))}
      </SelectContent>
    </Select>
  );
}

function tierValue(defs: DefinitionsView, group: string): NonNullable<ConditionsValue["min_tier"]> {
  return { group, min_tier_level: group ? only(defs.levelOptions(group)) : "" };
}

function TierPicker({
  id,
  value,
  defs,
  onChange,
}: {
  id: string;
  value: ConditionsValue["min_tier"];
  defs: DefinitionsView;
  onChange: (v: ConditionsValue["min_tier"]) => void;
}) {
  return (
    <Field>
      <div className="flex items-center justify-between">
        <FieldTitle label="最低会员级别" tip={partTips.tier} />
        <Button
          type="button"
          variant="outline"
          size="sm"
          onClick={() => onChange(value ? undefined : tierValue(defs, only(defs.tierGroupOptions)))}
        >
          {value ? "不限会员级别" : "限定会员级别"}
        </Button>
      </div>
      {!value ? (
        <p className="text-sm text-muted-foreground">不限会员级别。</p>
      ) : defs.loaded && defs.tierGroupOptions.length === 0 && !value.group ? (
        <p className="text-sm text-muted-foreground">{missing("会员级别")}</p>
      ) : (
        <div className="grid gap-4 @md:grid-cols-2">
          <Choose
            id={`${id}-group`}
            options={withCurrent(defs.tierGroupOptions, value.group)}
            value={value.group}
            placeholder="选择档位组"
            onChange={(group) => onChange(tierValue(defs, group))}
          />
          <Choose
            id={`${id}-level`}
            options={withCurrent(defs.levelOptions(value.group), value.min_tier_level)}
            value={value.min_tier_level}
            placeholder={value.group ? "选择级别" : "先选档位组"}
            onChange={(min_tier_level) => onChange({ ...value, min_tier_level })}
          />
        </div>
      )}
    </Field>
  );
}
