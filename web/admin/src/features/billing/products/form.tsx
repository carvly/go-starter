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
import { type DefinitionsView, missing, useDefinitions, withCurrent } from "../shared/definitions";
import { ConditionsField, conditionsValue } from "../shared/conditions";
import { productTips, timed } from "./help";

// schema 在生成的校验之外，按权益类型要求选上档位组和级别、功能或额度：生成的 schema 里这些字段对所有类型都是可选的，
// 不在这里拦住，空值会发到后端，变成一句给开发看的报错。
const schema = billingProductUpdateRequestMeta.form.superRefine((value, ctx) => {
  value.grants.forEach((g, i) => {
    const need = (field: string, message: string) => ctx.addIssue({ code: "custom", path: ["grants", i, field], message });
    if (g.type === "tier") {
      if (!g.group) need("group", "请选择档位组");
      if (!g.level) need("level", "请选择级别");
    } else if (!g.key) {
      need("key", g.type === "feature" ? "请选择功能" : "请选择额度");
    }
  });
});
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
    purchase_requires: conditionsValue(product?.purchase_requires),
    trial: product?.trial ? { duration: product.trial.duration, conditions: conditionsValue(product.trial.conditions) } : undefined,
    status: product?.status ?? "draft",
    version: product?.version ?? 1,
  };
}

export function ProductFormDialog({ product, trigger }: { product?: Product; trigger?: ReactElement }) {
  const dialog = useDialog();
  const save = useSaveProduct();
  const queryClient = useQueryClient();
  const navigate = useNavigate();
  const defs = useDefinitions();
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
                    {(f) => (
                      <f.SelectField
                        label="档位组"
                        tip={productTips.tierGroup}
                        options={withCurrent(defs.tierGroupOptions, grant.group)}
                        description={defs.loaded && defs.tierGroupOptions.length === 0 ? missing("档位组") : undefined}
                        disabled={disabled}
                        onChange={() => form.setFieldValue(`grants[${index}].level`, "")}
                      />
                    )}
                  </form.AppField>
                  <form.AppField name={`grants[${index}].level`}>
                    {(f) => (
                      <f.SelectField
                        label="级别"
                        tip={productTips.tierLevel}
                        options={withCurrent(defs.levelOptions(grant.group), grant.level)}
                        placeholder={grant.group ? "请选择" : "先选档位组"}
                        disabled={disabled}
                      />
                    )}
                  </form.AppField>
                </div>
              )}
              {grant.type === "feature" && (
                <div className="grid gap-4 sm:grid-cols-2">
                  <form.AppField name={`grants[${index}].key`}>
                    {(f) => (
                      <f.SelectField
                        label="功能"
                        tip={productTips.featureKey}
                        options={withCurrent(defs.featureOptions, grant.key)}
                        description={defs.loaded && defs.featureOptions.length === 0 ? missing("功能") : undefined}
                        disabled={disabled}
                      />
                    )}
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
                    {(f) => (
                      <f.SelectField
                        label="额度"
                        tip={productTips.quotaKey}
                        options={withCurrent(defs.quotaOptions, grant.key)}
                        description={defs.loaded && defs.quotaOptions.length === 0 ? missing("额度") : undefined}
                        disabled={disabled}
                      />
                    )}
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
      <form.Subscribe selector={(state) => state.values.kind}>{(kind) => <NothingToGrant kind={kind} defs={defs} />}</form.Subscribe>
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

      <form.AppField name="purchase_requires">
        {() => <ConditionsField label="谁能买" tip={productTips.purchaseRequires} parts={["tier", "rules"]} />}
      </form.AppField>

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
                  onClick={() => form.setFieldValue("trial", enabled ? undefined : { duration: "P7D", conditions: conditionsValue() })}
                >
                  {enabled ? "取消试用" : "设置试用"}
                </Button>
              </div>
              {enabled ? (
                <div className="space-y-4">
                  <form.AppField name="trial.duration">
                    {(f) => <f.PeriodField label="试用时长" defaultUnit="D" placeholder="7" />}
                  </form.AppField>
                  <form.AppField name="trial.conditions">
                    {() => <ConditionsField label="谁能试用" tip={productTips.trialRules} parts={["rules"]} />}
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

// NothingToGrant 在开发还没添加这类商品能发放的东西时提示：订阅和月卡必须发会员级别，其它商品至少要有功能或额度。
// 这时保存不了，打开对话框就说明原因，不等填完提交才报错。
function NothingToGrant({ kind, defs }: { kind: string; defs: DefinitionsView }) {
  if (!defs.loaded) return null;
  let message = "";
  if (timed(kind) && defs.tierGroupOptions.length === 0) {
    message = "订阅和月卡要发放会员级别，但产品里还没有会员级别，暂时建不了这类商品。可以在「系统 › 业务能力」复制说明发给开发添加。";
  } else if (!timed(kind) && defs.featureOptions.length === 0 && defs.quotaOptions.length === 0) {
    message = "产品里还没有可以发放的功能或额度，商品暂时没有东西可发，建不了。可以在「系统 › 业务能力」复制说明发给开发添加。";
  }
  if (!message) return null;
  return <p className="rounded-md border border-amber-300 bg-amber-50 p-3 text-sm text-amber-900">{message}</p>;
}
