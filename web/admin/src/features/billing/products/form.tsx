import { useQueryClient } from "@tanstack/react-query";
import { useNavigate } from "@tanstack/react-router";
import type { ReactElement } from "react";
import type { z } from "zod";

import { billingProductKindMeta, billingProductStatusMeta, billingProductUpdateRequestMeta } from "@/api/meta.gen";
import { useAppForm } from "@/components/form";
import { FormDrawer, useFormOpen } from "@/components/overlay";
import { Button } from "@/components/ui/button";
import { toast } from "@/components/ui/toast";
import { enumOptions } from "@/lib/enum-options";

import { billingProductQuery, type Product, useSaveProduct } from "../queries";
import { type DefinitionsView, missing, only, useDefinitions, withCurrent } from "../shared/definitions";
import { isCard, productTips } from "./help";

// 会员卡必须填每件时长，订阅不填：生成的 schema 里时长对两种类型都是可选的，不在这里拦住，空值会发到后端，
// 变成一句给开发看的报错。
const schema = billingProductUpdateRequestMeta.form.superRefine((value, ctx) => {
  if (isCard(value.kind) && !value.duration) ctx.addIssue({ code: "custom", path: ["duration"], message: "请填写每件时长" });
});
const fields = billingProductUpdateRequestMeta.fields;
type FormValue = z.input<typeof schema>;

function defaults(defs: DefinitionsView, product?: Product): FormValue {
  return {
    code: product?.code ?? "",
    kind: product?.kind ?? "membership_card",
    title: product?.title ?? "",
    description: product?.description ?? "",
    level: product ? String(product.level) : only(defs.levelOptions),
    duration: product?.duration ?? "",
    status: product?.status ?? "draft",
    version: product?.version ?? 1,
  };
}

// ProductFormDrawer 新建或编辑商品；新建成功后进入商品详情，提示添加上架项。
export function ProductFormDrawer({ product, trigger }: { product?: Product; trigger?: ReactElement }) {
  const drawer = useFormOpen();
  const save = useSaveProduct();
  const queryClient = useQueryClient();
  const navigate = useNavigate();
  const defs = useDefinitions();
  const form = useAppForm({
    defaultValues: defaults(defs, product),
    validators: { onSubmit: schema },
    onSubmit: async ({ value }) => {
      const body = schema.parse(value);
      const saved = await save.mutateAsync({ id: product?.id, body });
      drawer.close();
      if (product) {
        toast.add({ title: "商品已保存" });
        return;
      }
      toast.add({ title: "商品已新建", description: "下一步：在下方添加上架项，设置在哪里卖、卖多少钱。" });
      void navigate({ to: "/billing/products/$id", params: { id: saved.id } });
    },
  });
  const immutable = product !== undefined && product.status !== "draft";
  return (
    <FormDrawer
      trigger={trigger ?? <Button>新建商品</Button>}
      title={product ? "编辑商品" : "新建商品"}
      description={
        immutable
          ? "商品已发布，只能改名称、说明和状态；要改类型、级别或时长请新建商品。"
          : "商品决定用户买了得到哪一级会员、多长时间。保存后在商品详情里添加上架项，设置在哪里卖、卖多少钱。"
      }
      submitText="保存"
      form={form}
      open={drawer.open}
      onOpenChange={drawer.onOpenChange}
      loading={!defs.loaded}
      onOpen={() => form.reset(defaults(defs, product))}
      onConflict={
        product
          ? async () => {
              const latest = await queryClient.fetchQuery({ ...billingProductQuery(product.id), staleTime: 0 });
              form.reset(defaults(defs, latest));
            }
          : undefined
      }
    >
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
              if (!isCard(kind)) form.setFieldValue("duration", "");
            }}
          />
        )}
      </form.AppField>
      <form.AppField name="title">{(f) => <f.TextField label={fields.title.title} tip={productTips.title} />}</form.AppField>
      <form.AppField name="description">
        {(f) => <f.TextareaField label={fields.description.title} tip={productTips.description} />}
      </form.AppField>
      <form.Subscribe selector={(state) => [state.values.kind, state.values.level] as const}>
        {([kind, level]) => (
          <div className="grid gap-4 @md:grid-cols-2">
            <form.AppField name="level">
              {(f) => (
                <f.SelectField
                  label={fields.level.title}
                  tip={productTips.level}
                  options={withCurrent(defs.levelOptions, level)}
                  description={defs.loaded && defs.levelOptions.length === 0 ? missing("会员级别") : undefined}
                  disabled={immutable}
                />
              )}
            </form.AppField>
            {isCard(kind) && (
              <form.AppField name="duration">
                {(f) => <f.PeriodField label={fields.duration.title} tip={productTips.duration} placeholder="1" disabled={immutable} />}
              </form.AppField>
            )}
          </div>
        )}
      </form.Subscribe>
      <form.AppField name="status">
        {(f) => <f.SelectField label={fields.status.title} tip={productTips.status} options={enumOptions(billingProductStatusMeta)} />}
      </form.AppField>
    </FormDrawer>
  );
}
