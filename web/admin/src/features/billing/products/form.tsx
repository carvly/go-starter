import { useQueryClient } from "@tanstack/react-query";
import type { ReactElement } from "react";
import type { z } from "zod";

import {
  billingBucketKindMeta,
  billingGrantTypeMeta,
  billingProductKindMeta,
  billingProductStatusMeta,
  billingProductUpdateRequestMeta,
  billingRefundPolicyMeta,
} from "@/api/meta.gen";
import { useAppForm } from "@/components/form";
import { FormDialog, useDialog } from "@/components/overlay";
import { Button } from "@/components/ui/button";
import { toast } from "@/components/ui/toast";
import { enumOptions } from "@/lib/enum-options";

import { billingProductQuery, type Product, useSaveProduct } from "../queries";

const schema = billingProductUpdateRequestMeta.form;
const fields = billingProductUpdateRequestMeta.fields;
type FormValue = z.input<typeof schema>;

function emptyGrant(type: string) {
  return { type, group: "", level: "", key: "", duration: "", amount: "", kind: "", per: "", valid_for: "", on_refund: "" };
}

function defaults(product?: Product): FormValue {
  return {
    code: product?.code ?? "",
    kind: product?.kind ?? "non_renewing",
    title: product?.title ?? "",
    description: product?.description ?? "",
    period: product?.period ?? "",
    grants: product?.grants.map((g) => ({
      type: g.type,
      group: g.group ?? "",
      level: g.level === undefined ? "" : String(g.level),
      key: g.key ?? "",
      duration: g.duration ?? "",
      amount: g.amount === undefined ? "" : String(g.amount),
      kind: g.kind ?? "",
      per: g.per ?? "",
      valid_for: g.valid_for ?? "",
      on_refund: g.on_refund ?? "",
    })) ?? [emptyGrant("tier")],
    purchase_requires: product?.purchase_requires
      ? { group: product.purchase_requires.group, min_tier_level: String(product.purchase_requires.min_tier_level) }
      : undefined,
    trial: product?.trial ? { duration: product.trial.duration, rules: product.trial.rules ?? [] } : undefined,
    status: product?.status ?? "draft",
    version: product?.version ?? 1,
  };
}

export function ProductFormDialog({ product, trigger }: { product?: Product; trigger?: ReactElement }) {
  const dialog = useDialog();
  const save = useSaveProduct();
  const queryClient = useQueryClient();
  const form = useAppForm({
    defaultValues: defaults(product),
    validators: { onSubmit: schema },
    onSubmit: async ({ value }) => {
      const body = schema.parse(value);
      await save.mutateAsync({ id: product?.id, body });
      dialog.close();
      toast.add({ title: product ? "商品已保存" : "商品已新建" });
    },
  });
  const immutable = product !== undefined && product.status !== "draft";
  return (
    <FormDialog
      trigger={trigger ?? <Button>新建商品</Button>}
      title={product ? "编辑商品" : "新建商品"}
      description="商品决定发放什么；发布后要改编码、类型、周期或权益，请新建商品。时长示例：P1M、P7D。"
      submitText="保存"
      form={form}
      open={dialog.open}
      onOpenChange={dialog.onOpenChange}
      onOpen={() => form.reset(defaults(product))}
      onConflict={
        product
          ? async () => {
              const latest = await queryClient.fetchQuery({ ...billingProductQuery(product.id), staleTime: 0 });
              form.reset(defaults(latest));
            }
          : undefined
      }
    >
      <div className="grid gap-4 sm:grid-cols-2">
        <form.AppField name="code">{(f) => <f.TextField label={fields.code.title} disabled={immutable} />}</form.AppField>
        <form.AppField name="kind">
          {(f) => <f.SelectField label={fields.kind.title} options={enumOptions(billingProductKindMeta)} disabled={immutable} />}
        </form.AppField>
      </div>
      <form.AppField name="title">{(f) => <f.TextField label={fields.title.title} />}</form.AppField>
      <form.AppField name="description">{(f) => <f.TextareaField label={fields.description.title} />}</form.AppField>
      <div className="grid gap-4 sm:grid-cols-2">
        <form.AppField name="period">
          {(f) => <f.TextField label={fields.period.title} placeholder="P1M" disabled={immutable} />}
        </form.AppField>
        <form.AppField name="status">
          {(f) => <f.SelectField label={fields.status.title} options={enumOptions(billingProductStatusMeta)} />}
        </form.AppField>
      </div>

      <form.AppField name="grants" mode="array">
        {(f) => (
          <f.ArrayField
            label={fields.grants.title}
            itemLabel="权益"
            min={fields.grants.min}
            max={fields.grants.max}
            disabled={immutable}
            createItem={() => emptyGrant("feature")}
          >
            {(index) => (
              <>
                <form.AppField name={`grants[${index}].type`}>
                  {(f) => (
                    <>
                      <f.SelectField
                        label="权益类型"
                        options={enumOptions(billingGrantTypeMeta)}
                        disabled={immutable}
                        onChange={(type) => form.setFieldValue(`grants[${index}]`, emptyGrant(type))}
                      />
                      {f.state.value === "tier" && (
                        <div className="mt-4 grid gap-4 sm:grid-cols-2">
                          <form.AppField name={`grants[${index}].group`}>
                            {(child) => <child.TextField label="档位组" disabled={immutable} />}
                          </form.AppField>
                          <form.AppField name={`grants[${index}].level`}>
                            {(child) => <child.NumberField label="档位级别" disabled={immutable} />}
                          </form.AppField>
                        </div>
                      )}
                      {(f.state.value === "feature" || f.state.value === "quota") && (
                        <form.AppField name={`grants[${index}].key`}>
                          {(child) => (
                            <child.TextField label={f.state.value === "feature" ? "功能 Key" : "额度 Key"} disabled={immutable} />
                          )}
                        </form.AppField>
                      )}
                      {f.state.value === "feature" && (
                        <form.AppField name={`grants[${index}].duration`}>
                          {(child) => <child.TextField label="功能时长" placeholder="永久可留空；消耗型示例 P30D" disabled={immutable} />}
                        </form.AppField>
                      )}
                      {f.state.value === "quota" && (
                        <div className="mt-4 grid gap-4 sm:grid-cols-2">
                          <form.AppField name={`grants[${index}].amount`}>
                            {(child) => <child.NumberField label="额度数量" disabled={immutable} />}
                          </form.AppField>
                          <form.AppField name={`grants[${index}].kind`}>
                            {(child) => (
                              <child.SelectField label="额度种类" options={enumOptions(billingBucketKindMeta)} disabled={immutable} />
                            )}
                          </form.AppField>
                          <form.AppField name={`grants[${index}].per`}>
                            {(child) => <child.TextField label="额度周期" placeholder="周期额度示例 P1M" disabled={immutable} />}
                          </form.AppField>
                          <form.AppField name={`grants[${index}].valid_for`}>
                            {(child) => <child.TextField label="有效期" placeholder="加油包示例 P30D" disabled={immutable} />}
                          </form.AppField>
                        </div>
                      )}
                    </>
                  )}
                </form.AppField>
                <form.AppField name={`grants[${index}].on_refund`}>
                  {(child) => (
                    <child.SelectField label="退款策略" options={enumOptions(billingRefundPolicyMeta)} clearable disabled={immutable} />
                  )}
                </form.AppField>
              </>
            )}
          </f.ArrayField>
        )}
      </form.AppField>

      <form.Subscribe selector={(state) => state.values.purchase_requires !== undefined}>
        {(enabled) => (
          <div className="rounded-lg border p-4">
            <div className="mb-4 flex items-center justify-between">
              <span className="text-sm font-medium">购买资格</span>
              <Button
                type="button"
                variant="outline"
                size="sm"
                onClick={() => form.setFieldValue("purchase_requires", enabled ? undefined : { group: "", min_tier_level: "" })}
              >
                {enabled ? "不限购买资格" : "设置购买资格"}
              </Button>
            </div>
            {enabled && (
              <div className="grid gap-4 sm:grid-cols-2">
                <form.AppField name="purchase_requires.group">{(f) => <f.TextField label="档位组" />}</form.AppField>
                <form.AppField name="purchase_requires.min_tier_level">{(f) => <f.NumberField label="最低档位" />}</form.AppField>
              </div>
            )}
          </div>
        )}
      </form.Subscribe>

      <form.Subscribe selector={(state) => state.values.trial !== undefined}>
        {(enabled) => (
          <div className="rounded-lg border p-4">
            <div className="mb-4 flex items-center justify-between">
              <span className="text-sm font-medium">免费试用</span>
              <Button
                type="button"
                variant="outline"
                size="sm"
                onClick={() => form.setFieldValue("trial", enabled ? undefined : { duration: "", rules: [] })}
              >
                {enabled ? "移除试用" : "设置试用"}
              </Button>
            </div>
            {enabled && (
              <>
                <form.AppField name="trial.duration">{(f) => <f.TextField label="试用时长" placeholder="P7D" />}</form.AppField>
                <form.AppField name="trial.rules" mode="array">
                  {(f) => (
                    <f.ArrayField label="资格规则" itemLabel="规则" createItem={() => ""}>
                      {(index) => (
                        <form.AppField name={`trial.rules[${index}]`}>{(child) => <child.TextField label="规则名" />}</form.AppField>
                      )}
                    </f.ArrayField>
                  )}
                </form.AppField>
              </>
            )}
          </div>
        )}
      </form.Subscribe>
    </FormDialog>
  );
}
