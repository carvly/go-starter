import { useQueryClient } from "@tanstack/react-query";
import { useNavigate } from "@tanstack/react-router";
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
import { InfoTip } from "@/components/info-tip";
import { FormDialog, useDialog } from "@/components/overlay";
import { Button } from "@/components/ui/button";
import { toast } from "@/components/ui/toast";
import { enumOptions } from "@/lib/enum-options";

import { billingProductQuery, type Product, useSaveProduct } from "../queries";
import { productTips, timed } from "./help";

const schema = billingProductUpdateRequestMeta.form;
const fields = billingProductUpdateRequestMeta.fields;
type FormValue = z.input<typeof schema>;
type GrantValue = FormValue["grants"][number];

function emptyGrant(type: string): GrantValue {
  return { type, group: "", level: "", key: "", duration: "", amount: "", kind: "", per: "", valid_for: "", on_refund: "" };
}

// 各类权益、额度能选的退款策略，与服务端的校验一致；不在其中的选项不显示。
function refundOptions(grant: GrantValue) {
  const all = enumOptions(billingRefundPolicyMeta);
  const allowed =
    grant.type !== "quota" ? ["revoke", "keep"] : grant.kind === "topup" ? ["revoke_refunded"] : ["revoke_remaining", "prorate", "keep"];
  return all.filter((o) => allowed.includes(o.value));
}

// fitGrants 在换商品类型时清掉新类型用不上的权益字段，避免提交后才被告知不能填。
function fitGrants(grants: GrantValue[], kind: string): GrantValue[] {
  return grants.map((g) => {
    if (g.type === "feature" && kind !== "consumable") return { ...g, duration: "" };
    if (g.type !== "quota") return g;
    if (timed(kind)) return { ...g, kind: "", valid_for: "", on_refund: g.kind === "topup" ? "" : g.on_refund };
    const next = { ...g, per: "" };
    return kind === "consumable" || next.kind !== "topup" ? next : { ...next, kind: "", on_refund: "" };
  });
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
  const navigate = useNavigate();
  const form = useAppForm({
    defaultValues: defaults(product),
    validators: { onSubmit: schema },
    onSubmit: async ({ value }) => {
      const body = schema.parse(value);
      const saved = await save.mutateAsync({ id: product?.id, body });
      dialog.close();
      if (product) {
        toast.add({ title: "商品已保存" });
        return;
      }
      toast.add({ title: "商品已新建", description: "下一步：在下方添加上架项，设置在哪里卖、卖多少钱。" });
      void navigate({ to: "/billing/products/$id", params: { id: saved.id } });
    },
  });
  const immutable = product !== undefined && product.status !== "draft";
  const grantFields = (index: number, kind: string, disabled: boolean) => {
    const typeOptions = enumOptions(billingGrantTypeMeta).filter((o) => timed(kind) || o.value !== "tier");
    const bucketOptions = enumOptions(billingBucketKindMeta).filter(
      (o) => o.value === "addon" || (o.value === "topup" && kind === "consumable"),
    );
    return (
      <form.Subscribe selector={(state) => state.values.grants[index]}>
        {(grant) =>
          grant && (
            <>
              <form.AppField name={`grants[${index}].type`}>
                {(f) => (
                  <f.SelectField
                    label="权益类型"
                    tip={productTips.grants}
                    options={typeOptions}
                    disabled={disabled}
                    onChange={(type) => form.setFieldValue(`grants[${index}]`, emptyGrant(type))}
                  />
                )}
              </form.AppField>
              {grant.type === "tier" && (
                <div className="grid gap-4 sm:grid-cols-2">
                  <form.AppField name={`grants[${index}].group`}>
                    {(f) => <f.TextField label="档位组" tip={productTips.tierGroup} placeholder="plan" disabled={disabled} />}
                  </form.AppField>
                  <form.AppField name={`grants[${index}].level`}>
                    {(f) => <f.NumberField label="级别" tip={productTips.tierLevel} placeholder="2" disabled={disabled} />}
                  </form.AppField>
                </div>
              )}
              {grant.type === "feature" && (
                <div className="grid gap-4 sm:grid-cols-2">
                  <form.AppField name={`grants[${index}].key`}>
                    {(f) => <f.TextField label="功能名" tip={productTips.featureKey} placeholder="export_pdf" disabled={disabled} />}
                  </form.AppField>
                  {kind === "consumable" && (
                    <form.AppField name={`grants[${index}].duration`}>
                      {(f) => (
                        <f.PeriodField
                          label="开通时长"
                          tip={productTips.featureDuration}
                          defaultUnit="D"
                          placeholder="不填为永久"
                          disabled={disabled}
                        />
                      )}
                    </form.AppField>
                  )}
                </div>
              )}
              {grant.type === "quota" && (
                <div className="grid gap-4 sm:grid-cols-2">
                  <form.AppField name={`grants[${index}].key`}>
                    {(f) => <f.TextField label="额度名" tip={productTips.quotaKey} placeholder="credits" disabled={disabled} />}
                  </form.AppField>
                  <form.AppField name={`grants[${index}].amount`}>
                    {(f) => <f.NumberField label="数量" tip={productTips.quotaAmount} placeholder="1000" disabled={disabled} />}
                  </form.AppField>
                  {timed(kind) ? (
                    <form.AppField name={`grants[${index}].per`}>
                      {(f) => <f.PeriodField label="多久发一次" tip={productTips.quotaPer} placeholder="1" disabled={disabled} />}
                    </form.AppField>
                  ) : (
                    <form.AppField name={`grants[${index}].kind`}>
                      {(f) => (
                        <f.SelectField
                          label="额度种类"
                          tip={productTips.quotaKind}
                          options={bucketOptions}
                          placeholder="加油包"
                          disabled={disabled}
                          onChange={() => {
                            form.setFieldValue(`grants[${index}].on_refund`, "");
                            form.setFieldValue(`grants[${index}].valid_for`, "");
                          }}
                        />
                      )}
                    </form.AppField>
                  )}
                  {!timed(kind) && grant.kind !== "topup" && (
                    <form.AppField name={`grants[${index}].valid_for`}>
                      {(f) => (
                        <f.PeriodField
                          label="有效期"
                          tip={productTips.quotaValidFor}
                          defaultUnit="D"
                          placeholder="不填为永不过期"
                          disabled={disabled}
                        />
                      )}
                    </form.AppField>
                  )}
                </div>
              )}
              <form.AppField name={`grants[${index}].on_refund`}>
                {(f) => (
                  <f.SelectField
                    label="退款后"
                    tip={productTips.onRefund}
                    options={refundOptions(grant)}
                    placeholder="默认"
                    clearable
                    disabled={disabled}
                  />
                )}
              </form.AppField>
            </>
          )
        }
      </form.Subscribe>
    );
  };
  return (
    <FormDialog
      trigger={trigger ?? <Button>新建商品</Button>}
      title={product ? "编辑商品" : "新建商品"}
      description={
        immutable
          ? "商品已发布，只能改名称、说明、购买资格、试用和状态；要改其它内容请新建商品。"
          : "商品决定用户买了得到什么。保存后在商品详情里添加上架项，设置在哪里卖、卖多少钱。"
      }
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
        <form.AppField name="code">
          {(f) => <f.TextField label={fields.code.title} tip={productTips.code} placeholder="pro_monthly" disabled={immutable} />}
        </form.AppField>
        <form.AppField name="kind">
          {(f) => (
            <f.SelectField
              label={fields.kind.title}
              tip={productTips.kind}
              options={enumOptions(billingProductKindMeta)}
              disabled={immutable}
              onChange={(kind) => {
                form.setFieldValue("grants", fitGrants(form.getFieldValue("grants"), kind));
                if (!timed(kind)) {
                  form.setFieldValue("period", "");
                  form.setFieldValue("trial", undefined);
                }
              }}
            />
          )}
        </form.AppField>
      </div>
      <form.AppField name="title">{(f) => <f.TextField label={fields.title.title} tip={productTips.title} />}</form.AppField>
      <form.AppField name="description">
        {(f) => <f.TextareaField label={fields.description.title} tip={productTips.description} />}
      </form.AppField>
      <form.Subscribe selector={(state) => state.values.kind}>
        {(kind) => (
          <div className="grid gap-4 sm:grid-cols-2">
            {timed(kind) && (
              <form.AppField name="period">
                {(f) => <f.PeriodField label={fields.period.title} tip={productTips.period} placeholder="1" disabled={immutable} />}
              </form.AppField>
            )}
            <form.AppField name="status">
              {(f) => (
                <f.SelectField label={fields.status.title} tip={productTips.status} options={enumOptions(billingProductStatusMeta)} />
              )}
            </form.AppField>
          </div>
        )}
      </form.Subscribe>

      <form.Subscribe selector={(state) => state.values.kind}>
        {(kind) => (
          <form.AppField name="grants" mode="array">
            {(f) => (
              <f.ArrayField
                label={fields.grants.title}
                tip={productTips.grants}
                itemLabel="权益"
                min={fields.grants.min}
                max={fields.grants.max}
                disabled={immutable}
                createItem={() => emptyGrant(timed(kind) ? "quota" : "feature")}
              >
                {(index) => grantFields(index, kind, immutable)}
              </f.ArrayField>
            )}
          </form.AppField>
        )}
      </form.Subscribe>

      <form.Subscribe selector={(state) => state.values.purchase_requires !== undefined}>
        {(enabled) => (
          <div className="rounded-lg border p-4">
            <div className="mb-4 flex items-center justify-between">
              <span className="flex items-center gap-1.5 text-sm font-medium">
                购买资格
                <InfoTip>{productTips.purchaseRequires}</InfoTip>
              </span>
              <Button
                type="button"
                variant="outline"
                size="sm"
                onClick={() => form.setFieldValue("purchase_requires", enabled ? undefined : { group: "", min_tier_level: "" })}
              >
                {enabled ? "改为不限" : "设置购买资格"}
              </Button>
            </div>
            {enabled ? (
              <div className="grid gap-4 sm:grid-cols-2">
                <form.AppField name="purchase_requires.group">
                  {(f) => <f.TextField label="档位组" tip={productTips.tierGroup} placeholder="plan" />}
                </form.AppField>
                <form.AppField name="purchase_requires.min_tier_level">
                  {(f) => <f.NumberField label="最低级别" tip="用户在这个档位组里至少要达到第几级才能买。" />}
                </form.AppField>
              </div>
            ) : (
              <p className="text-sm text-muted-foreground">所有用户都能买。</p>
            )}
          </div>
        )}
      </form.Subscribe>

      <form.Subscribe selector={(state) => [state.values.kind, state.values.trial !== undefined] as const}>
        {([kind, enabled]) =>
          timed(kind) && (
            <div className="rounded-lg border p-4">
              <div className="mb-4 flex items-center justify-between">
                <span className="flex items-center gap-1.5 text-sm font-medium">
                  免费试用
                  <InfoTip>{productTips.trial}</InfoTip>
                </span>
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  onClick={() => form.setFieldValue("trial", enabled ? undefined : { duration: "P7D", rules: [] })}
                >
                  {enabled ? "取消试用" : "设置试用"}
                </Button>
              </div>
              {enabled ? (
                <div className="space-y-4">
                  <form.AppField name="trial.duration">
                    {(f) => <f.PeriodField label="试用时长" defaultUnit="D" placeholder="7" />}
                  </form.AppField>
                  <form.AppField name="trial.rules" mode="array">
                    {(f) => <f.TagsField label="试用条件" tip={productTips.trialRules} placeholder="输入规则名后回车，如 new_user" />}
                  </form.AppField>
                </div>
              ) : (
                <p className="text-sm text-muted-foreground">不提供试用。</p>
              )}
            </div>
          )
        }
      </form.Subscribe>
    </FormDialog>
  );
}
