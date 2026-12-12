// 字段组件按 0005 的字段类型矩阵一种类型一个，经 useAppForm 的 form.AppField 使用。
// 表单里的值一律是字符串（开关是布尔值）：输入框里的内容先原样保存，提交时再由 zod schema
// 校验并转换（整数、金额换成最小货币单位，见 src/lib/field-schemas.ts）。
import { createFormHookContexts } from "@tanstack/react-form";
import { CalendarIcon, X } from "lucide-react";
import { type ComponentProps, type ReactNode, useState } from "react";
import { zhCN } from "react-day-picker/locale";

import { Button } from "@/components/ui/button";
import { Calendar } from "@/components/ui/calendar";
import { Checkbox } from "@/components/ui/checkbox";
import { Field, FieldContent, FieldDescription, FieldError, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import { Textarea } from "@/components/ui/textarea";
import { InfoTip } from "@/components/info-tip";
import { formatDay, parseDay } from "@/lib/format";
import { currencyUnit, minorDigits } from "@/lib/money";
import { type PeriodUnit, periodUnits, simplePeriod } from "@/lib/period";
import { toggleSelection } from "@/lib/selection";

export const { fieldContext, formContext, useFieldContext, useFormContext } = createFormHookContexts();

// tip 是标签旁 ⓘ 里的说明：字段是什么、怎么填、填了有什么影响；一直要看到的提示用 description。
type BaseProps = { label: string; description?: ReactNode; tip?: ReactNode };

// FieldTitle 是字段的标签，有说明时后面接 ⓘ。ⓘ 不放进 <label>：点它只打开说明，不聚焦输入框。
export function FieldTitle({ label, tip, htmlFor }: { label: string; tip?: ReactNode; htmlFor?: string }) {
  if (!tip) return <FieldLabel htmlFor={htmlFor}>{label}</FieldLabel>;
  return (
    <div className="flex items-center gap-1.5">
      <FieldLabel htmlFor={htmlFor}>{label}</FieldLabel>
      <InfoTip label={`${label}的说明`}>{tip}</InfoTip>
    </div>
  );
}

// errors 里既可能是 zod 的 issue（有 message），也可能是字符串（服务端错误写回时用）。
function toErrors(errors: unknown[]): { message?: string }[] {
  return errors.map((e) => (typeof e === "string" ? { message: e } : (e as { message?: string })));
}

// useStringField 是所有输入类字段共用的状态：显示错误的时机、值的修改。
// 服务端返回的、能归到某个字段的错误（如"当前密码不正确"）写进字段的 errorMap.onServer：
// form.setFieldMeta(name, (m) => ({ ...m, errorMap: { ...m.errorMap, onServer: message } }))。
// 用户一改这个字段就清掉，不必等下次提交。
function useStringField() {
  const field = useFieldContext<string>();
  const invalid = field.state.meta.isTouched && field.state.meta.errors.length > 0;
  const change = (value: string) => {
    if (field.state.meta.errorMap.onServer !== undefined) {
      field.setMeta((m) => ({ ...m, errorMap: { ...m.errorMap, onServer: undefined } }));
    }
    field.handleChange(value);
  };
  return { field, invalid, change };
}

function FieldShell({
  label,
  description,
  tip,
  htmlFor,
  invalid,
  errors,
  children,
}: BaseProps & { htmlFor: string; invalid: boolean; errors: unknown[]; children: ReactNode }) {
  return (
    <Field data-invalid={invalid || undefined}>
      <FieldTitle label={label} tip={tip} htmlFor={htmlFor} />
      {children}
      {description && <FieldDescription>{description}</FieldDescription>}
      {invalid && <FieldError errors={toErrors(errors)} />}
    </Field>
  );
}

type TextFieldProps = BaseProps &
  Pick<ComponentProps<typeof Input>, "type" | "autoComplete" | "autoFocus" | "placeholder" | "inputMode" | "disabled">;

export function TextField({ label, description, tip, type = "text", ...props }: TextFieldProps) {
  const { field, invalid, change } = useStringField();
  return (
    <FieldShell label={label} description={description} tip={tip} htmlFor={field.name} invalid={invalid} errors={field.state.meta.errors}>
      <Input
        id={field.name}
        name={field.name}
        type={type}
        value={field.state.value}
        onBlur={field.handleBlur}
        onChange={(e) => change(e.target.value)}
        aria-invalid={invalid || undefined}
        {...props}
      />
    </FieldShell>
  );
}

export function PasswordField(props: Omit<TextFieldProps, "type">) {
  return <TextField type="password" {...props} />;
}

// NumberField 是整数（矩阵的 int）。不用 type="number"：它会接受 1e3、滚轮会误改数值，
// 清空和非法输入时拿到的都是空字符串，没法提示"请输入整数"。
export function NumberField(props: Omit<TextFieldProps, "type" | "inputMode">) {
  return <TextField inputMode="numeric" autoComplete="off" {...props} />;
}

// MoneyField 按币种的主单位输入（人民币是元），后面显示单位；schema 用同一币种的 moneyInput() 换成最小单位提交。
// 不传币种按人民币（见 lib/money.ts）。
export function MoneyField({
  label,
  description,
  tip,
  currency,
  ...props
}: Omit<TextFieldProps, "type" | "inputMode"> & { currency?: string }) {
  const { field, invalid, change } = useStringField();
  return (
    <FieldShell label={label} description={description} tip={tip} htmlFor={field.name} invalid={invalid} errors={field.state.meta.errors}>
      <div className="flex items-center gap-2">
        <Input
          id={field.name}
          name={field.name}
          inputMode={minorDigits(currency) > 0 ? "decimal" : "numeric"}
          autoComplete="off"
          value={field.state.value}
          onBlur={field.handleBlur}
          onChange={(e) => change(e.target.value)}
          aria-invalid={invalid || undefined}
          {...props}
        />
        <span className="shrink-0 text-sm text-muted-foreground">{currencyUnit(currency)}</span>
      </div>
    </FieldShell>
  );
}

export function TextareaField({ label, description, tip }: BaseProps) {
  const { field, invalid, change } = useStringField();
  return (
    <FieldShell label={label} description={description} tip={tip} htmlFor={field.name} invalid={invalid} errors={field.state.meta.errors}>
      <Textarea
        id={field.name}
        name={field.name}
        value={field.state.value}
        onBlur={field.handleBlur}
        onChange={(e) => change(e.target.value)}
        aria-invalid={invalid || undefined}
      />
    </FieldShell>
  );
}

export function SwitchField({ label, description, tip }: BaseProps) {
  const field = useFieldContext<boolean>();
  return (
    <Field orientation="horizontal">
      <Switch id={field.name} checked={field.state.value} onCheckedChange={(checked) => field.handleChange(checked)} />
      <FieldTitle label={label} tip={tip} htmlFor={field.name} />
      {description && <FieldDescription>{description}</FieldDescription>}
    </Field>
  );
}

export type Option = { value: string; label: string; disabled?: boolean };

// SelectField 是枚举（矩阵的 enum）。值为空字符串表示还没选，必填由 schema 判断。clearable 用于非必填
// 的枚举：选过之后可以清回"未选择"（下拉框本身没有空选项）。
export function SelectField({
  label,
  description,
  tip,
  options,
  placeholder = "请选择",
  clearable,
  disabled,
  onChange,
}: BaseProps & {
  options: readonly Option[];
  placeholder?: string;
  clearable?: boolean;
  disabled?: boolean;
  onChange?: (value: string) => void;
}) {
  const { field, invalid, change } = useStringField();
  const items = options.map((o) => ({ value: o.value, label: o.label, disabled: o.disabled }));
  return (
    <FieldShell label={label} description={description} tip={tip} htmlFor={field.name} invalid={invalid} errors={field.state.meta.errors}>
      <div className="flex items-center gap-1">
        <Select
          items={items}
          value={field.state.value || null}
          disabled={disabled}
          onValueChange={(v) => {
            change(v ?? "");
            onChange?.(v ?? "");
            field.handleBlur();
          }}
        >
          <SelectTrigger id={field.name} className="w-full flex-1" aria-invalid={invalid || undefined}>
            <SelectValue placeholder={placeholder} />
          </SelectTrigger>
          <SelectContent>
            {items.map((o) => (
              <SelectItem key={o.value} value={o.value} disabled={o.disabled}>
                {o.label}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
        {clearable && field.state.value && <ClearButton onClear={() => change("")} />}
      </div>
    </FieldShell>
  );
}

function PickerTrigger({ id, empty, invalid, children }: { id: string; empty: boolean; invalid: boolean; children: ReactNode }) {
  return (
    <PopoverTrigger
      render={<Button id={id} variant="outline" className="flex-1 justify-start font-normal data-[empty=true]:text-muted-foreground" />}
      data-empty={empty}
      aria-invalid={invalid || undefined}
    >
      <CalendarIcon />
      {children}
    </PopoverTrigger>
  );
}

function ClearButton({ onClear }: { onClear: () => void }) {
  return (
    <Button variant="ghost" size="icon-sm" aria-label="清除" onClick={onClear}>
      <X />
    </Button>
  );
}

// DateField 是日期（矩阵的 date），值是 yyyy-mm-dd，和接口的 format: date 一致。
export function DateField({ label, description, tip, placeholder = "选择日期" }: BaseProps & { placeholder?: string }) {
  const { field, invalid, change } = useStringField();
  const [open, setOpen] = useState(false);
  const selected = parseDay(field.state.value);
  return (
    <FieldShell label={label} description={description} tip={tip} htmlFor={field.name} invalid={invalid} errors={field.state.meta.errors}>
      <div className="flex items-center gap-1">
        <Popover open={open} onOpenChange={setOpen}>
          <PickerTrigger id={field.name} empty={!selected} invalid={invalid}>
            {selected ? field.state.value : placeholder}
          </PickerTrigger>
          <PopoverContent className="w-auto p-0" align="start">
            <Calendar
              mode="single"
              locale={zhCN}
              captionLayout="dropdown"
              defaultMonth={selected}
              selected={selected}
              onSelect={(d) => {
                change(d ? formatDay(d) : "");
                field.handleBlur();
                setOpen(false);
              }}
            />
          </PopoverContent>
        </Popover>
        {selected && <ClearButton onClear={() => change("")} />}
      </div>
    </FieldShell>
  );
}

const pad = (n: number) => String(n).padStart(2, "0");

// DateTimeField 是时间点（矩阵的 datetime），值是 RFC 3339（UTC），页面上按浏览器所在时区选日期和时分。
export function DateTimeField({ label, description, tip, placeholder = "选择时间" }: BaseProps & { placeholder?: string }) {
  const { field, invalid, change } = useStringField();
  const value = field.state.value ? new Date(field.state.value) : undefined;
  const current = value && !Number.isNaN(value.getTime()) ? value : undefined;
  const time = current ? `${pad(current.getHours())}:${pad(current.getMinutes())}` : "00:00";
  const set = (day: Date, hhmm: string) => {
    const [h, m] = hhmm.split(":").map(Number);
    change(new Date(day.getFullYear(), day.getMonth(), day.getDate(), h, m).toISOString());
  };
  return (
    <FieldShell label={label} description={description} tip={tip} htmlFor={field.name} invalid={invalid} errors={field.state.meta.errors}>
      <div className="flex items-center gap-1">
        <Popover onOpenChange={(open) => !open && field.handleBlur()}>
          <PickerTrigger id={field.name} empty={!current} invalid={invalid}>
            {current ? `${formatDay(current)} ${time}` : placeholder}
          </PickerTrigger>
          <PopoverContent className="w-auto p-0" align="start">
            <Calendar
              mode="single"
              locale={zhCN}
              captionLayout="dropdown"
              defaultMonth={current}
              selected={current}
              onSelect={(d) => d && set(d, time)}
            />
            <div className="flex items-center gap-2 border-t p-3">
              <span className="text-sm text-muted-foreground">时间</span>
              <Input
                type="time"
                aria-label="时间"
                className="w-32"
                value={time}
                onChange={(e) => e.target.value && set(current ?? new Date(), e.target.value)}
              />
            </div>
          </PopoverContent>
        </Popover>
        {current && <ClearButton onClear={() => change("")} />}
      </div>
    </FieldShell>
  );
}

// PeriodField 是时长（P1M、P7D 这样的 ISO 8601 写法）：页面上填数字、选单位，值仍是 ISO 字符串。数字清空表示不填。
// 已存的值是组合写法（P1Y6M）时拆不成一个单位，改成原样的文本框，避免悄悄改写。
export function PeriodField({
  label,
  description,
  tip,
  disabled,
  defaultUnit = "M",
  placeholder,
}: BaseProps & { disabled?: boolean; defaultUnit?: PeriodUnit; placeholder?: string }) {
  const { field, invalid, change } = useStringField();
  const simple = simplePeriod(field.state.value);
  const [unit, setUnit] = useState<PeriodUnit>(simple?.unit ?? defaultUnit);
  const current = simple?.unit ?? unit;
  const shell = { label, description, tip, htmlFor: field.name, invalid, errors: field.state.meta.errors };
  if (field.state.value && !simple) {
    return (
      <FieldShell {...shell}>
        <Input
          id={field.name}
          name={field.name}
          value={field.state.value}
          disabled={disabled}
          onBlur={field.handleBlur}
          onChange={(e) => change(e.target.value)}
          aria-invalid={invalid || undefined}
        />
      </FieldShell>
    );
  }
  const set = (count: string, u: PeriodUnit) => change(count ? `P${count}${u}` : "");
  return (
    <FieldShell {...shell}>
      <div className="flex items-center gap-2">
        <Input
          id={field.name}
          name={field.name}
          inputMode="numeric"
          autoComplete="off"
          className="flex-1"
          placeholder={placeholder}
          value={simple?.count ?? ""}
          disabled={disabled}
          onBlur={field.handleBlur}
          onChange={(e) => set(e.target.value.replace(/\D/g, "").replace(/^0+/, ""), current)}
          aria-invalid={invalid || undefined}
        />
        <Select
          items={periodUnits}
          value={current}
          disabled={disabled}
          onValueChange={(v) => {
            if (!v) return;
            setUnit(v);
            if (simple) set(simple.count, v);
          }}
        >
          <SelectTrigger className="w-24" aria-label={`${label}的单位`}>
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            {periodUnits.map((u) => (
              <SelectItem key={u.value} value={u.value}>
                {u.label}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
      </div>
    </FieldShell>
  );
}

// TagsField 是一组短文本（如可见范围里的平台、地区）：常用值点一下加入，其它值输入后回车加入，空表示不限。
export function TagsField({
  label,
  description,
  tip,
  suggestions = [],
  placeholder = "输入后回车添加",
  normalize = (v: string) => v.trim(),
}: BaseProps & { suggestions?: readonly Option[]; placeholder?: string; normalize?: (value: string) => string }) {
  const field = useFieldContext<string[]>();
  const [draft, setDraft] = useState("");
  const values = field.state.value;
  const labelOf = (v: string) => suggestions.find((s) => s.value === v)?.label;
  const add = (raw: string) => {
    const v = normalize(raw);
    if (v && !values.includes(v)) field.pushValue(v);
    setDraft("");
  };
  const remove = (v: string) => field.handleChange(values.filter((x) => x !== v));
  const rest = suggestions.filter((s) => !values.includes(s.value));
  const invalid = field.state.meta.isTouched && field.state.meta.errors.length > 0;
  return (
    <FieldShell label={label} description={description} tip={tip} htmlFor={field.name} invalid={invalid} errors={field.state.meta.errors}>
      <div className="flex flex-wrap items-center gap-1.5">
        {values.length === 0 && <span className="text-sm text-muted-foreground">不限</span>}
        {values.map((v) => (
          <span key={v} className="inline-flex items-center gap-1 rounded-md border bg-muted px-2 py-0.5 text-sm">
            {labelOf(v) ? `${labelOf(v)}（${v}）` : v}
            <button
              type="button"
              aria-label={`移除 ${v}`}
              className="text-muted-foreground hover:text-foreground"
              onClick={() => remove(v)}
            >
              <X className="size-3" />
            </button>
          </span>
        ))}
      </div>
      {rest.length > 0 && (
        <div className="flex flex-wrap gap-1.5">
          {rest.map((s) => (
            <Button key={s.value} type="button" variant="outline" size="xs" onClick={() => add(s.value)}>
              + {s.label}
            </Button>
          ))}
        </div>
      )}
      <Input
        id={field.name}
        value={draft}
        placeholder={placeholder}
        onChange={(e) => setDraft(e.target.value)}
        onBlur={() => {
          if (draft) add(draft);
          field.handleBlur();
        }}
        onKeyDown={(e) => {
          if (e.key === "Enter") {
            e.preventDefault();
            add(draft);
          }
        }}
      />
    </FieldShell>
  );
}

export type PickerOption = { value: string; label: string; hint?: string };

// PickerSource 是 PickerField 的数据来源：q 是搜索框里的关键字，selected 是已选的值。返回搜索结果和已选值的名称
// （名称还没取到时返回 undefined，显示原值）。它是一个 hook，PickerField 每次渲染都调用，所以同一个字段要一直传同一个。
export type PickerSource = (query: { q: string; selected: readonly string[] }) => {
  results: readonly PickerOption[];
  labelOf: (value: string) => string | undefined;
};

// PickerField 是从服务端搜出来的对象里选（如商品）：上面是已选的项（显示名称，可移除），下面是搜索框和结果。
// multiple 时值是字符串数组，否则是字符串（选新的替换旧的）。管理员看到的是名称，提交的是 ID。
export function PickerField({
  label,
  description,
  tip,
  multiple,
  useSource,
  placeholder = "输入名称或编码搜索",
  empty = "没有找到",
}: BaseProps & { multiple?: boolean; useSource: PickerSource; placeholder?: string; empty?: string }) {
  const field = useFieldContext<string | string[]>();
  const [q, setQ] = useState("");
  const raw = field.state.value;
  const values = Array.isArray(raw) ? raw : raw ? [raw] : [];
  const { results, labelOf } = useSource({ q: q.trim(), selected: values });
  const choose = (v: string) => {
    if (!multiple) field.handleChange(v);
    else if (!values.includes(v)) field.handleChange([...values, v]);
    field.handleBlur();
  };
  const remove = (v: string) => field.handleChange(multiple ? values.filter((x) => x !== v) : "");
  const invalid = field.state.meta.isTouched && field.state.meta.errors.length > 0;
  return (
    <FieldShell label={label} description={description} tip={tip} htmlFor={field.name} invalid={invalid} errors={field.state.meta.errors}>
      {values.length > 0 && (
        <div className="flex flex-wrap items-center gap-1.5">
          {values.map((v) => (
            <span key={v} className="inline-flex items-center gap-1 rounded-md border bg-muted px-2 py-0.5 text-sm">
              {labelOf(v) ?? v}
              <button
                type="button"
                aria-label={`移除 ${labelOf(v) ?? v}`}
                className="text-muted-foreground hover:text-foreground"
                onClick={() => remove(v)}
              >
                <X className="size-3" />
              </button>
            </span>
          ))}
        </div>
      )}
      <Input
        id={field.name}
        value={q}
        placeholder={placeholder}
        onChange={(e) => setQ(e.target.value)}
        aria-invalid={invalid || undefined}
      />
      <div className="max-h-48 overflow-y-auto rounded-md border">
        {results.length === 0 ? (
          <p className="px-3 py-2 text-sm text-muted-foreground">{empty}</p>
        ) : (
          results.map((o) => {
            const chosen = values.includes(o.value);
            return (
              <button
                key={o.value}
                type="button"
                disabled={chosen}
                className="flex w-full items-center justify-between gap-3 px-3 py-1.5 text-left text-sm hover:bg-muted disabled:text-muted-foreground disabled:hover:bg-transparent"
                onClick={() => choose(o.value)}
              >
                <span>{o.label}</span>
                <span className="text-xs text-muted-foreground">{chosen ? "已选" : o.hint}</span>
              </button>
            );
          })
        )}
      </div>
    </FieldShell>
  );
}

export type ChecklistOption = { value: string; label: string; description?: string };

// ChecklistField 是从一组固定的项里多选（如开发登记好的试用条件）：每项显示名称和说明，不能输入列表外的值，空表示不限。
// 值是集合（见 src/lib/selection.ts），默认值也要用 selection 规范化。
// 已选的值不在列表里（后来被停用）时仍列出，可以取消勾选。没有可选项时显示 empty。
export function ChecklistField({
  label,
  description,
  tip,
  options,
  empty,
  unknownLabel = (v: string) => `已停用（${v}）`,
  inline,
}: BaseProps & {
  options: readonly ChecklistOption[];
  empty: ReactNode;
  unknownLabel?: (value: string) => string;
  // inline 把选项排成一行（放不下换行），适合名称短、没有说明的选项。
  inline?: boolean;
}) {
  const field = useFieldContext<string[]>();
  const values = field.state.value;
  const stale = values.filter((v) => !options.some((o) => o.value === v)).map((v) => ({ value: v, label: unknownLabel(v) }));
  const items: readonly ChecklistOption[] = [...options, ...stale];
  const toggle = (v: string, checked: boolean) => field.handleChange(toggleSelection(values, [v], checked));
  const invalid = field.state.meta.isTouched && field.state.meta.errors.length > 0;
  return (
    <FieldShell label={label} description={description} tip={tip} htmlFor={field.name} invalid={invalid} errors={field.state.meta.errors}>
      {items.length === 0 ? (
        <p className="text-sm text-muted-foreground">{empty}</p>
      ) : (
        <div id={field.name} className={inline ? "flex flex-wrap gap-x-6 gap-y-3" : "flex flex-col gap-3"}>
          {items.map((o) => {
            const id = `${field.name}-${o.value}`;
            return (
              <Field key={o.value} orientation="horizontal">
                <Checkbox id={id} checked={values.includes(o.value)} onCheckedChange={(checked) => toggle(o.value, checked)} />
                <FieldContent>
                  <FieldLabel htmlFor={id}>{o.label}</FieldLabel>
                  {o.description && <FieldDescription>{o.description}</FieldDescription>}
                </FieldContent>
              </Field>
            );
          })}
        </div>
      )}
    </FieldShell>
  );
}
