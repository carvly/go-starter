import type { ReactNode } from "react";

import type { components } from "@/api/schema";
import { FieldTitle, useFieldContext } from "@/components/form/fields";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Field, FieldContent, FieldDescription, FieldError, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { selection, toggleSelection } from "@/lib/selection";

import { type DefinitionsView, missing, noneToChoose, staleLabel, useDefinitions, withCurrent } from "./definitions";

// 上架项的可见范围、免费试用、优惠共用同一种条件（后端 domain.Conditions），各处只允许其中一部分：
// client 是端、系统、版本，level 是最低会员级别，rules 是开发添加的条件。表单、显示都经过这里。

type Conditions = components["schemas"]["BillingConditions"];
export type ConditionPart = "client" | "level" | "rules";

// ConditionsValue 是表单里的条件：输入框里的值都是字符串，提交时由 schema 转换。
export type ConditionsValue = {
  platforms: string[];
  os: string[];
  min_version: string;
  max_version: string;
  // min_level 为空表示不限会员级别。
  min_level: string;
  rules: string[];
};

export function conditionsValue(c?: Conditions): ConditionsValue {
  return {
    platforms: selection(c?.platforms ?? []),
    os: selection(c?.os ?? []),
    min_version: c?.min_version ?? "",
    max_version: c?.max_version ?? "",
    min_level: c?.min_level ? String(c.min_level) : "",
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
  if (c.min_level) parts.push(`${defs.levelTitle(c.min_level)}及以上会员`);
  if (c.rules?.length) parts.push(c.rules.map(defs.ruleTitle).join("、"));
  return parts.length ? parts.join("；") : none;
}

const partTips: Record<ConditionPart, string> = {
  client: "按用户所在的端、系统和 App 版本限定，不选不限。端和系统由用户的设备上报，只决定展示，不是安全限制。",
  level: "只有现在的会员级别不低于这一级的用户满足，更高的级别也满足，例如“会员专享价”。不限时所有用户都满足，包括不是会员的。",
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
            label="系统"
            tip="用户设备的系统，对网页、App、小程序都生效。例如只选 iOS，iPhone 上的 App、浏览器和小程序都满足；只想限定小程序时，同时在“端”里只选微信小程序。在微信开发者工具里调试小程序时系统是“小程序开发者工具”，没选它就看不到。全选等于不限，建议不选。"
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
      {parts.includes("level") && <LevelPicker id={id} value={v.min_level} defs={defs} onChange={(min_level) => set({ min_level })} />}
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

function LevelPicker({ id, value, defs, onChange }: { id: string; value: string; defs: DefinitionsView; onChange: (v: string) => void }) {
  const limited = value !== "";
  // 限定时先选上最低的级别：选最低一级时含全部会员，管理员再按需要调高。
  const first = defs.levelOptions[0]?.value ?? "";
  const options = withCurrent(defs.levelOptions, value).map((o) => ({ ...o, label: `${o.label}及以上` }));
  return (
    <Field>
      <div className="flex items-center justify-between">
        <FieldTitle label="最低会员级别" tip={partTips.level} htmlFor={limited ? `${id}-level` : undefined} />
        <Button type="button" variant="outline" size="sm" disabled={!limited && !first} onClick={() => onChange(limited ? "" : first)}>
          {limited ? "不限会员级别" : "限定会员级别"}
        </Button>
      </div>
      {!limited ? (
        <p className="text-sm text-muted-foreground">
          {defs.loaded && defs.levelOptions.length === 0 ? missing("会员级别") : "不限会员级别。"}
        </p>
      ) : (
        <Select items={options} value={value} onValueChange={(x) => onChange(x ?? "")}>
          <SelectTrigger id={`${id}-level`} className="w-full">
            <SelectValue placeholder="选择级别" />
          </SelectTrigger>
          <SelectContent>
            {options.map((o) => (
              <SelectItem key={o.value} value={o.value}>
                {o.label}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
      )}
    </Field>
  );
}
