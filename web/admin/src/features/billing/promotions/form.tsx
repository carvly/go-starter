import { useQueryClient } from "@tanstack/react-query";
import type { ReactElement } from "react";
import type { z } from "zod";

import {
  billingDiscountMeta,
  billingDiscountTypeMeta,
  billingPromotionConditionsMeta,
  billingPromotionStatusMeta,
  billingPromotionUpdateRequestMeta,
} from "@/api/meta.gen";
import { useAppForm } from "@/components/form";
import { FormDialog, useDialog } from "@/components/overlay";
import { Button } from "@/components/ui/button";
import { toast } from "@/components/ui/toast";
import { enumOptions } from "@/lib/enum-options";
import { centsToYuan } from "@/lib/money";

import { billingPromotionQuery, type Promotion, useSavePromotion } from "../queries";

const schema = billingPromotionUpdateRequestMeta.form;
const fields = billingPromotionUpdateRequestMeta.fields;
const discountFields = billingDiscountMeta.fields;
const conditionFields = billingPromotionConditionsMeta.fields;
type FormValue = z.input<typeof schema>;

function defaults(promotion?: Promotion): FormValue {
  return {
    name: promotion?.name ?? "",
    code: promotion?.code ?? "",
    product_ids: promotion?.product_ids ?? [""],
    discount: {
      type: promotion?.discount.type ?? "percent",
      percent: promotion?.discount.percent === undefined ? "20" : String(promotion.discount.percent),
      amounts: promotion?.discount.amounts?.map((v) => ({ currency: v.currency, amount_cents: centsToYuan(v.amount_cents) })) ?? [],
    },
    bonus: promotion?.bonus
      ? { key: promotion.bonus.key, amount: String(promotion.bonus.amount), valid_for: promotion.bonus.valid_for ?? "" }
      : undefined,
    conditions: {
      min_tier: promotion?.conditions.min_tier
        ? { group: promotion.conditions.min_tier.group, min_tier_level: String(promotion.conditions.min_tier.min_tier_level) }
        : undefined,
      platforms: promotion?.conditions.platforms ?? [],
      regions: promotion?.conditions.regions ?? [],
      user_ids: promotion?.conditions.user_ids ?? [],
      rules: promotion?.conditions.rules ?? [],
    },
    total_limit: promotion === undefined ? "0" : String(promotion.total_limit),
    once_per_user: promotion?.once_per_user ?? true,
    starts_at: promotion?.starts_at ?? "",
    ends_at: promotion?.ends_at ?? "",
    status: promotion?.status ?? "disabled",
    version: promotion?.version ?? 1,
  };
}

export function PromotionFormDialog({ promotion, trigger }: { promotion?: Promotion; trigger?: ReactElement }) {
  const dialog = useDialog();
  const save = useSavePromotion();
  const queryClient = useQueryClient();
  const form = useAppForm({
    defaultValues: defaults(promotion),
    validators: { onSubmit: schema },
    onSubmit: async ({ value }) => {
      await save.mutateAsync({ id: promotion?.id, body: schema.parse(value) });
      dialog.close();
      toast.add({ title: promotion ? "优惠已保存" : "优惠已新建，确认配置后再启用" });
    },
  });
  return (
    <FormDialog
      trigger={trigger ?? <Button>新建优惠</Button>}
      title={promotion ? "编辑优惠" : "新建优惠"}
      description="新优惠默认停用。停用后不能再用于新订单，已下单的金额和赠送不受影响。"
      submitText="保存"
      form={form}
      open={dialog.open}
      onOpenChange={dialog.onOpenChange}
      onOpen={() => form.reset(defaults(promotion))}
      onConflict={
        promotion
          ? async () => {
              const latest = await queryClient.fetchQuery({ ...billingPromotionQuery(promotion.id), staleTime: 0 });
              form.reset(defaults(latest));
            }
          : undefined
      }
    >
      <div className="grid gap-4 sm:grid-cols-2">
        <form.AppField name="name">{(f) => <f.TextField label={fields.name.title} />}</form.AppField>
        <form.AppField name="code">{(f) => <f.TextField label={fields.code.title} />}</form.AppField>
      </div>
      <form.AppField name="product_ids" mode="array">
        {(f) => (
          <f.ArrayField label={fields.product_ids.title} itemLabel="商品" min={fields.product_ids.min} createItem={() => ""}>
            {(index) => <form.AppField name={`product_ids[${index}]`}>{(child) => <child.TextField label="商品 ID" />}</form.AppField>}
          </f.ArrayField>
        )}
      </form.AppField>
      <form.AppField name="discount.type">
        {(f) => (
          <f.SelectField
            label={discountFields.type.title}
            options={enumOptions(billingDiscountTypeMeta)}
            onChange={(type) => {
              if (type === "percent") form.setFieldValue("discount.amounts", []);
              else form.setFieldValue("discount.percent", "");
            }}
          />
        )}
      </form.AppField>
      <form.Subscribe selector={(state) => state.values.discount.type}>
        {(type) =>
          type === "percent" ? (
            <form.AppField name="discount.percent">{(f) => <f.NumberField label={discountFields.percent.title} />}</form.AppField>
          ) : (
            <form.AppField name="discount.amounts" mode="array">
              {(f) => (
                <f.ArrayField
                  label={discountFields.amounts.title}
                  itemLabel="金额"
                  max={discountFields.amounts.max}
                  createItem={() => ({ currency: "CNY", amount_cents: "" })}
                >
                  {(index) => (
                    <div className="grid gap-4 sm:grid-cols-2">
                      <form.AppField name={`discount.amounts[${index}].currency`}>
                        {(child) => <child.TextField label="币种" placeholder="CNY" />}
                      </form.AppField>
                      <form.AppField name={`discount.amounts[${index}].amount_cents`}>
                        {(child) => <child.MoneyField label="金额" />}
                      </form.AppField>
                    </div>
                  )}
                </f.ArrayField>
              )}
            </form.AppField>
          )
        }
      </form.Subscribe>
      <form.Subscribe selector={(state) => state.values.bonus !== undefined}>
        {(enabled) => (
          <div className="rounded-lg border p-4">
            <div className="mb-4 flex items-center justify-between">
              <span className="text-sm font-medium">{fields.bonus.title}</span>
              <Button
                type="button"
                variant="outline"
                size="sm"
                onClick={() => form.setFieldValue("bonus", enabled ? undefined : { key: "", amount: "", valid_for: "" })}
              >
                {enabled ? "移除赠送" : "添加赠送"}
              </Button>
            </div>
            {enabled && (
              <div className="grid gap-4 sm:grid-cols-3">
                <form.AppField name="bonus.key">{(f) => <f.TextField label="额度 Key" />}</form.AppField>
                <form.AppField name="bonus.amount">{(f) => <f.NumberField label="数量" />}</form.AppField>
                <form.AppField name="bonus.valid_for">{(f) => <f.TextField label="有效期" placeholder="P30D" />}</form.AppField>
              </div>
            )}
          </div>
        )}
      </form.Subscribe>
      <form.Subscribe selector={(state) => state.values.conditions.min_tier !== undefined}>
        {(enabled) => (
          <div className="rounded-lg border p-4">
            <div className="mb-4 flex items-center justify-between">
              <span className="text-sm font-medium">最低档位</span>
              <Button
                type="button"
                variant="outline"
                size="sm"
                onClick={() => form.setFieldValue("conditions.min_tier", enabled ? undefined : { group: "", min_tier_level: "" })}
              >
                {enabled ? "不限最低档位" : "设置最低档位"}
              </Button>
            </div>
            {enabled && (
              <div className="grid gap-4 sm:grid-cols-2">
                <form.AppField name="conditions.min_tier.group">{(f) => <f.TextField label="档位组" />}</form.AppField>
                <form.AppField name="conditions.min_tier.min_tier_level">{(f) => <f.NumberField label="最低档位" />}</form.AppField>
              </div>
            )}
          </div>
        )}
      </form.Subscribe>
      {(
        [
          ["conditions.platforms", conditionFields.platforms.title],
          ["conditions.regions", conditionFields.regions.title],
          ["conditions.user_ids", conditionFields.user_ids.title],
          ["conditions.rules", conditionFields.rules.title],
        ] as const
      ).map(([name, label]) => (
        <form.AppField key={name} name={name} mode="array">
          {(f) => (
            <f.ArrayField label={label} itemLabel="取值" createItem={() => ""}>
              {(index) => <form.AppField name={`${name}[${index}]`}>{(child) => <child.TextField label="取值" />}</form.AppField>}
            </f.ArrayField>
          )}
        </form.AppField>
      ))}
      <div className="grid gap-4 sm:grid-cols-2">
        <form.AppField name="total_limit">{(f) => <f.NumberField label={fields.total_limit.title} />}</form.AppField>
        <form.AppField name="status">
          {(f) => <f.SelectField label={fields.status.title} options={enumOptions(billingPromotionStatusMeta)} />}
        </form.AppField>
        <form.AppField name="starts_at">{(f) => <f.DateTimeField label={fields.starts_at.title} />}</form.AppField>
        <form.AppField name="ends_at">{(f) => <f.DateTimeField label={fields.ends_at.title} />}</form.AppField>
      </div>
      <form.AppField name="once_per_user">{(f) => <f.SwitchField label={fields.once_per_user.title} />}</form.AppField>
    </FormDialog>
  );
}
