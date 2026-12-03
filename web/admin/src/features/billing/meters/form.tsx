import { useQuery, useQueryClient } from "@tanstack/react-query";
import { z } from "zod";

import { billingMeterCreateRequestMeta, billingRateCreateRequestMeta } from "@/api/meta.gen";
import { useAppForm } from "@/components/form";
import { FormDialog, useDialog } from "@/components/overlay";
import { Button } from "@/components/ui/button";
import { toast } from "@/components/ui/toast";

import { billingGrantKeysQuery, billingMeterQuery, type Meter, useCreateRate, useSaveMeter } from "../queries";

const meterSchema = billingMeterCreateRequestMeta.form.extend({ version: z.number().int() });
type MeterValue = z.input<typeof meterSchema>;

function meterDefaults(meter?: Meter): MeterValue {
  return {
    code: meter?.code ?? "",
    name: meter?.name ?? "",
    unit: meter?.unit ?? "",
    quota_key: meter?.quota_key ?? "",
    tier_group: meter?.tier_group ?? "",
    version: meter?.version ?? 1,
  };
}

// keyOptions 把可选值转成下拉选项；编辑时字段只读，当前值不在列表里也照样显示。
function keyOptions(values: readonly string[] | undefined, current?: string) {
  const all = new Set(values ?? []);
  if (current) all.add(current);
  return [...all].map((v) => ({ value: v, label: v }));
}

export function MeterFormDialog({ meter }: { meter?: Meter }) {
  const dialog = useDialog();
  const { data: keys } = useQuery({ ...billingGrantKeysQuery(), enabled: dialog.open });
  const quotaKeys = keyOptions(keys?.quota_keys, meter?.quota_key);
  const tierGroups = keyOptions(keys?.tier_groups, meter?.tier_group);
  const save = useSaveMeter();
  const queryClient = useQueryClient();
  const form = useAppForm({
    defaultValues: meterDefaults(meter),
    validators: { onSubmit: meterSchema },
    onSubmit: async ({ value }) => {
      await save.mutateAsync({ code: meter?.code, body: meterSchema.parse(value) });
      dialog.close();
      toast.add({ title: meter ? "计量项已保存" : "计量项已新建" });
    },
  });
  return (
    <FormDialog
      trigger={<Button variant={meter ? "outline" : "default"}>{meter ? "编辑" : "新建计量项"}</Button>}
      title={meter ? "编辑计量项" : "新建计量项"}
      description="编码、扣哪种额度和档位组创建后不能修改，否则以前的扣费记录会对不上。"
      submitText="保存"
      form={form}
      open={dialog.open}
      onOpenChange={dialog.onOpenChange}
      onOpen={() => form.reset(meterDefaults(meter))}
      onConflict={
        meter
          ? async () => {
              const latest = await queryClient.fetchQuery({ ...billingMeterQuery(meter.code), staleTime: 0 });
              form.reset(meterDefaults(latest));
            }
          : undefined
      }
    >
      <div className="grid gap-4 sm:grid-cols-2">
        <form.AppField name="code">{(f) => <f.TextField label="编码" disabled={meter !== undefined} />}</form.AppField>
        <form.AppField name="name">{(f) => <f.TextField label="名称" />}</form.AppField>
        <form.AppField name="unit">{(f) => <f.TextField label="单位" placeholder="如 次、张、token" />}</form.AppField>
        <form.AppField name="quota_key">
          {(f) => (
            <f.SelectField
              label="扣哪种额度"
              description={quotaKeys.length === 0 ? "还没有商品声明额度：先在商品的权益里添加额度，再来新建计量项。" : "用量扣的是哪种额度"}
              options={quotaKeys}
              disabled={meter !== undefined}
            />
          )}
        </form.AppField>
        <form.AppField name="tier_group">
          {(f) => (
            <f.SelectField
              label="档位组"
              description="选了之后可以给不同档位定不同费率；不选只有通用费率"
              options={tierGroups}
              placeholder="不按档位区分"
              clearable
              disabled={meter !== undefined}
            />
          )}
        </form.AppField>
      </div>
    </FormDialog>
  );
}

export function RateFormDialog({ code }: { code: string }) {
  const dialog = useDialog();
  const create = useCreateRate(code);
  const schema = billingRateCreateRequestMeta.form;
  const form = useAppForm({
    defaultValues: { tier_level: "", credits: "", per_units: "", effective_from: "" },
    validators: { onSubmit: schema },
    onSubmit: async ({ value }) => {
      await create.mutateAsync(schema.parse(value));
      dialog.close();
      toast.add({ title: "费率版本已追加" });
    },
  });
  return (
    <FormDialog
      trigger={<Button>追加费率</Button>}
      title="追加费率版本"
      description="费率只追加、不修改；用量按发生时刻选择当时生效的版本。档位级别留空表示通用费率。"
      submitText="追加"
      form={form}
      open={dialog.open}
      onOpenChange={dialog.onOpenChange}
      onOpen={() => form.reset()}
    >
      <div className="grid gap-4 sm:grid-cols-2">
        <form.AppField name="tier_level">{(f) => <f.NumberField label="档位级别" />}</form.AppField>
        <form.AppField name="credits">{(f) => <f.NumberField label="扣减额度" />}</form.AppField>
        <form.AppField name="per_units">{(f) => <f.NumberField label="计价单位数" />}</form.AppField>
        <form.AppField name="effective_from">{(f) => <f.DateTimeField label="生效时间（留空为现在）" />}</form.AppField>
      </div>
    </FormDialog>
  );
}
