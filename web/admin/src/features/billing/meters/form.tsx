import { useQueryClient } from "@tanstack/react-query";
import { z } from "zod";

import { billingMeterCreateRequestMeta, billingRateCreateRequestMeta } from "@/api/meta.gen";
import { useAppForm } from "@/components/form";
import { FormDialog, useDialog } from "@/components/overlay";
import { Button } from "@/components/ui/button";
import { toast } from "@/components/ui/toast";

import { billingMeterQuery, type Meter, useCreateRate, useSaveMeter } from "../queries";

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

export function MeterFormDialog({ meter }: { meter?: Meter }) {
  const dialog = useDialog();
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
      description="编码、额度 Key 和档位组决定已扣用量的含义，创建后不能修改。"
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
        <form.AppField name="unit">{(f) => <f.TextField label="单位" placeholder="千 token" />}</form.AppField>
        <form.AppField name="quota_key">{(f) => <f.TextField label="额度 Key" disabled={meter !== undefined} />}</form.AppField>
        <form.AppField name="tier_group">{(f) => <f.TextField label="档位组" disabled={meter !== undefined} />}</form.AppField>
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
