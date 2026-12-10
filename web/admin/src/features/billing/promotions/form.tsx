import { useQuery, useQueryClient } from "@tanstack/react-query";
import type { ReactElement } from "react";
import type { z } from "zod";

import {
  billingDiscountMeta,
  billingDiscountTypeMeta,
  billingPromotionStatusMeta,
  billingPromotionUpdateRequestMeta,
} from "@/api/meta.gen";
import { useAppForm } from "@/components/form";
import { FieldTitle } from "@/components/form/fields";
import { FormDrawer, useFormOpen } from "@/components/overlay";
import { Button } from "@/components/ui/button";
import { toast } from "@/components/ui/toast";
import { enumOptions } from "@/lib/enum-options";
import { centsToYuan } from "@/lib/money";

import { billingChannelsQuery, billingPromotionQuery, type Promotion, useSavePromotion } from "../queries";
import { ConditionsField, conditionsValue } from "../shared/conditions";
import { useDefinitions, withCurrent } from "../shared/definitions";
import { useAnyProductSource } from "../shared/products";
import { promotionTips as tips } from "./help";

const schema = billingPromotionUpdateRequestMeta.form;
const fields = billingPromotionUpdateRequestMeta.fields;
const discountFields = billingDiscountMeta.fields;
type FormValue = z.input<typeof schema>;

function defaults(promotion?: Promotion, productId?: string): FormValue {
  return {
    name: promotion?.name ?? "",
    code: promotion?.code ?? "",
    product_ids: promotion?.product_ids ?? (productId ? [productId] : []),
    discount: {
      type: promotion?.discount.type ?? "percent",
      percent: promotion?.discount.percent === undefined ? "20" : String(promotion.discount.percent),
      amounts: promotion?.discount.amounts?.map((v) => ({ currency: v.currency, amount_cents: centsToYuan(v.amount_cents) })) ?? [],
    },
    conditions: conditionsValue(promotion?.conditions),
    total_limit: promotion === undefined ? "0" : String(promotion.total_limit),
    once_per_user: promotion?.once_per_user ?? true,
    starts_at: promotion?.starts_at ?? "",
    ends_at: promotion?.ends_at ?? "",
    status: promotion?.status ?? "disabled",
    version: promotion?.version ?? 1,
  };
}

// PromotionFormDrawer 新建或编辑优惠；从商品详情页新建时传 productId，适用商品自动带上这个商品。
export function PromotionFormDrawer({
  promotion,
  productId,
  trigger,
}: {
  promotion?: Promotion;
  productId?: string;
  trigger?: ReactElement;
}) {
  const drawer = useFormOpen();
  const save = useSavePromotion();
  const queryClient = useQueryClient();
  const { data: channels } = useQuery(billingChannelsQuery());
  const defs = useDefinitions();
  const currencies = [...new Set((channels?.items ?? []).flatMap((c) => c.currencies))];
  const form = useAppForm({
    defaultValues: defaults(promotion, productId),
    validators: { onSubmit: schema },
    onSubmit: async ({ value }) => {
      await save.mutateAsync({ id: promotion?.id, body: schema.parse(value) });
      drawer.close();
      toast.add({ title: promotion ? "优惠已保存" : "优惠已新建，确认配置后再启用" });
    },
  });
  return (
    <FormDrawer
      trigger={trigger ?? <Button>新建优惠</Button>}
      title={promotion ? "编辑优惠" : "新建优惠"}
      description="新优惠默认停用，确认配置后再启用。停用后不能再用于新订单，已下单的金额不受影响。"
      submitText="保存"
      form={form}
      open={drawer.open}
      onOpenChange={drawer.onOpenChange}
      loading={!channels || !defs.loaded}
      onOpen={() => form.reset(defaults(promotion, productId))}
      onConflict={
        promotion
          ? async () => {
              const latest = await queryClient.fetchQuery({ ...billingPromotionQuery(promotion.id), staleTime: 0 });
              form.reset(defaults(latest));
            }
          : undefined
      }
    >
      <form.AppField name="name">{(f) => <f.TextField label={fields.name.title} tip={tips.name} />}</form.AppField>
      <form.AppField name="code">{(f) => <f.TextField label="优惠码" tip={tips.code} placeholder="留空表示自动适用" />}</form.AppField>
      <form.AppField name="product_ids" mode="array">
        {(f) => <f.PickerField label="适用商品" tip={tips.products} multiple useSource={useAnyProductSource} />}
      </form.AppField>
      <form.AppField name="discount.type">
        {(f) => (
          <f.SelectField
            label={discountFields.type.title}
            tip={tips.discountType}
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
            <form.AppField name="discount.percent">
              {(f) => <f.NumberField label="减去百分之几" description="1 到 99，填 20 表示打八折。" />}
            </form.AppField>
          ) : (
            <form.AppField name="discount.amounts" mode="array">
              {(f) => (
                <f.ArrayField
                  label={discountFields.amounts.title}
                  tip={tips.amounts}
                  itemLabel="金额"
                  max={Math.min(discountFields.amounts.max ?? 20, Math.max(currencies.length, 1))}
                  createItem={() => ({
                    currency: currencies.find((c) => !form.state.values.discount.amounts?.some((a) => a.currency === c)) ?? "",
                    amount_cents: "",
                  })}
                >
                  {(index) => (
                    <div className="grid gap-4 @md:grid-cols-2">
                      <form.AppField name={`discount.amounts[${index}].currency`}>
                        {(child) => (
                          <child.SelectField
                            label="币种"
                            options={withCurrent(
                              currencies.map((c) => ({ value: c, label: c })),
                              form.state.values.discount.amounts?.[index]?.currency,
                            )}
                          />
                        )}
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
      <form.AppField name="conditions">
        {() => <ConditionsField label="谁能用" tip={tips.conditions} parts={["client", "tier", "rules"]} />}
      </form.AppField>
      <form.Subscribe selector={(state) => state.values.total_limit}>
        {(limit) => {
          const unlimited = limit === "0";
          return (
            <div className="rounded-lg border p-4">
              <div className="flex items-center justify-between">
                <FieldTitle label="总名额" tip={tips.totalLimit} />
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  onClick={() => form.setFieldValue("total_limit", unlimited ? "100" : "0")}
                >
                  {unlimited ? "限制名额" : "不限名额"}
                </Button>
              </div>
              {unlimited ? (
                <p className="mt-2 text-sm text-muted-foreground">不限名额</p>
              ) : (
                <div className="mt-4">
                  <form.AppField name="total_limit">{(f) => <f.NumberField label="最多用多少次" placeholder="100" />}</form.AppField>
                </div>
              )}
            </div>
          );
        }}
      </form.Subscribe>
      <div className="grid gap-4 @md:grid-cols-2">
        <form.AppField name="starts_at">
          {(f) => <f.DateTimeField label={fields.starts_at.title} tip={tips.period} placeholder="立即开始" />}
        </form.AppField>
        <form.AppField name="ends_at">
          {(f) => <f.DateTimeField label={fields.ends_at.title} tip={tips.period} placeholder="一直有效" />}
        </form.AppField>
      </div>
      <form.AppField name="status">
        {(f) => <f.SelectField label={fields.status.title} tip={tips.status} options={enumOptions(billingPromotionStatusMeta)} />}
      </form.AppField>
      <form.AppField name="once_per_user">
        {(f) => <f.SwitchField label={fields.once_per_user.title} tip={tips.oncePerUser} />}
      </form.AppField>
    </FormDrawer>
  );
}
