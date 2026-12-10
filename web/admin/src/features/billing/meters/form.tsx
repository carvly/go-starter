import { billingRateCreateRequestMeta } from "@/api/meta.gen";
import { useAppForm } from "@/components/form";
import { FormDrawer, useFormOpen } from "@/components/overlay";
import { Button } from "@/components/ui/button";
import { toast } from "@/components/ui/toast";

import { useCreateRate } from "../queries";
import { useDefinitions } from "../shared/definitions";

// RateFormDrawer 给计量项追加一条价格。
export function RateFormDrawer({ code }: { code: string }) {
  const drawer = useFormOpen();
  const defs = useDefinitions();
  const create = useCreateRate(code);
  const schema = billingRateCreateRequestMeta.form;
  const form = useAppForm({
    defaultValues: { tier_level: "", credits: "", per_units: "", effective_from: "" },
    validators: { onSubmit: schema },
    onSubmit: async ({ value }) => {
      await create.mutateAsync(schema.parse(value));
      drawer.close();
      toast.add({ title: "价格已追加" });
    },
  });
  const meter = defs.meter(code);
  const unit = meter?.unit ?? "";
  const quota = meter ? defs.quotaTitle(meter.quota) : "额度";
  return (
    <FormDrawer
      trigger={<Button>追加价格</Button>}
      title="追加价格"
      description="价格只追加、不修改；每次使用按发生时当时生效的价格计算。"
      submitText="追加"
      form={form}
      open={drawer.open}
      onOpenChange={drawer.onOpenChange}
      loading={!defs.loaded}
      onOpen={() => form.reset()}
    >
      {meter?.tier_group && (
        <form.AppField name="tier_level">
          {(f) => (
            <f.SelectField
              label={`${defs.tierGroupTitle(meter.tier_group ?? "")}级别`}
              description="不选是通用价格，没有专属价格的用户都用它。"
              options={defs.levelOptions(meter.tier_group ?? "")}
              placeholder="通用价格"
              clearable
            />
          )}
        </form.AppField>
      )}
      <div className="grid gap-4 @md:grid-cols-2">
        <form.AppField name="per_units">
          {(f) => <f.NumberField label={`每用多少${unit}`} description={`例如每 1000 ${unit}扣 3 ${quota}，这里填 1000。`} />}
        </form.AppField>
        <form.AppField name="credits">{(f) => <f.NumberField label={`扣多少${quota}`} />}</form.AppField>
      </div>
      <form.AppField name="effective_from">
        {(f) => <f.DateTimeField label="生效时间" placeholder="现在" tip="留空从现在生效。填将来的时间可以提前安排调价，到点自动生效。" />}
      </form.AppField>
    </FormDrawer>
  );
}
