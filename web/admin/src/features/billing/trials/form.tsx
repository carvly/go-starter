import { useQueryClient } from "@tanstack/react-query";
import type { ReactElement } from "react";
import type { z } from "zod";

import { billingTrialSaveRequestMeta } from "@/api/meta.gen";
import { useAppForm } from "@/components/form";
import { FormDrawer, useFormOpen } from "@/components/overlay";
import { Button } from "@/components/ui/button";
import { toast } from "@/components/ui/toast";

import { billingTrialQuery, type Trial, useSaveTrial } from "../queries";
import { ConditionsField, conditionsValue } from "../shared/conditions";
import { type DefinitionsView, missing, only, useDefinitions, withCurrent } from "../shared/definitions";
import { trialTips as tips } from "./help";

const schema = billingTrialSaveRequestMeta.form;
const fields = billingTrialSaveRequestMeta.fields;
type FormValue = z.input<typeof schema>;

// defaults 是表单打开时的内容。从没保存过的设置级别是 0，这时只有一个级别就直接选上。
function defaults(defs: DefinitionsView, trial: Trial): FormValue {
  return {
    enabled: trial.enabled,
    level: trial.level > 0 ? String(trial.level) : only(defs.levelOptions),
    duration: trial.duration || "P3D",
    conditions: conditionsValue(trial.conditions),
    version: trial.version,
  };
}

// TrialFormDrawer 编辑全项目唯一的一份免费试用设置。
export function TrialFormDrawer({ trial, trigger }: { trial: Trial; trigger?: ReactElement }) {
  const drawer = useFormOpen();
  const save = useSaveTrial();
  const queryClient = useQueryClient();
  const defs = useDefinitions();
  const form = useAppForm({
    defaultValues: defaults(defs, trial),
    validators: { onSubmit: schema },
    onSubmit: async ({ value }) => {
      const body = schema.parse(value);
      await save.mutateAsync(body);
      drawer.close();
      toast.add({ title: body.enabled ? "免费试用已保存，用户现在可以领取" : "免费试用已保存，目前停用，用户领不到" });
    },
  });
  return (
    <FormDrawer
      trigger={trigger ?? <Button>编辑设置</Button>}
      title="免费试用设置"
      description="全项目一份。改了只影响之后的领取，已经领到的按领取时的级别和时长。"
      submitText="保存"
      form={form}
      open={drawer.open}
      onOpenChange={drawer.onOpenChange}
      loading={!defs.loaded}
      onOpen={() => form.reset(defaults(defs, trial))}
      onConflict={async () => {
        // 详情查询就是表单内容的来源：取回最新的同时写回它，页面重新渲染也不会把表单换回旧版本。
        const latest = await queryClient.fetchQuery({ ...billingTrialQuery(), staleTime: 0 });
        form.reset(defaults(defs, latest));
      }}
    >
      <form.AppField name="enabled">{(f) => <f.SwitchField label="启用" tip={tips.enabled} />}</form.AppField>
      <form.Subscribe selector={(state) => state.values.level}>
        {(level) => (
          <div className="grid gap-4 @md:grid-cols-2">
            <form.AppField name="level">
              {(f) => (
                <f.SelectField
                  label={fields.level.title}
                  tip={tips.level}
                  options={withCurrent(defs.levelOptions, level)}
                  description={defs.levelOptions.length === 0 ? missing("会员级别") : undefined}
                />
              )}
            </form.AppField>
            <form.AppField name="duration">
              {(f) => <f.PeriodField label={fields.duration.title} tip={tips.duration} defaultUnit="D" placeholder="3" />}
            </form.AppField>
          </div>
        )}
      </form.Subscribe>
      <form.AppField name="conditions">{() => <ConditionsField label="谁能领" tip={tips.rules} parts={["rules"]} />}</form.AppField>
    </FormDrawer>
  );
}
