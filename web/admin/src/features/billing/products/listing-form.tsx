import { useQueryClient } from "@tanstack/react-query";
import type { z } from "zod";

import { billingListingStatusMeta, billingListingUpdateRequestMeta, billingPriceSourceMeta } from "@/api/meta.gen";
import { useAppForm } from "@/components/form";
import { FormDialog, useDialog } from "@/components/overlay";
import { Button } from "@/components/ui/button";
import { toast } from "@/components/ui/toast";
import { enumOptions } from "@/lib/enum-options";
import { centsToYuan } from "@/lib/money";

import { billingProductQuery, type Listing, useSaveListing } from "../queries";

const schema = billingListingUpdateRequestMeta.form;
const fields = billingListingUpdateRequestMeta.fields;
type FormValue = z.input<typeof schema>;

function defaults(listing?: Listing): FormValue {
  return {
    channel: listing?.channel ?? "wechatpay",
    channel_app: listing?.channel_app ?? "",
    external_ref: listing?.external_ref ?? [],
    price_source: listing?.price_source ?? "merchant",
    audience: {
      platforms: listing?.audience.platforms ?? [],
      os: listing?.audience.os ?? [],
      min_version: listing?.audience.min_version ?? "",
      max_version: listing?.audience.max_version ?? "",
      regions: listing?.audience.regions ?? [],
    },
    starts_at: listing?.starts_at ?? "",
    ends_at: listing?.ends_at ?? "",
    sort: listing === undefined ? "0" : String(listing.sort),
    status: listing?.status ?? "draft",
    prices: listing
      ? (listing.prices ?? []).map((p) => ({ currency: p.currency, amount_cents: centsToYuan(p.amount_cents) }))
      : [{ currency: "CNY", amount_cents: "" }],
    version: listing?.version ?? 1,
  };
}

export function ListingFormDialog({ productId, listing }: { productId: string; listing?: Listing }) {
  const dialog = useDialog();
  const save = useSaveListing();
  const queryClient = useQueryClient();
  const form = useAppForm({
    defaultValues: defaults(listing),
    validators: { onSubmit: schema },
    onSubmit: async ({ value }) => {
      const body = schema.parse(value);
      await save.mutateAsync({ id: listing?.id, productId, body });
      dialog.close();
      toast.add({ title: listing ? "上架项已保存" : "上架项已新建" });
    },
  });
  return (
    <FormDialog
      trigger={<Button variant={listing ? "outline" : "default"}>{listing ? "编辑" : "添加上架项"}</Button>}
      title={listing ? "编辑上架项" : "添加上架项"}
      description="上架项决定商品在哪个渠道、对哪些端、以什么价格售卖。"
      submitText="保存"
      form={form}
      open={dialog.open}
      onOpenChange={dialog.onOpenChange}
      onOpen={() => form.reset(defaults(listing))}
      onConflict={
        listing
          ? async () => {
              const latest = await queryClient.fetchQuery({ ...billingProductQuery(productId), staleTime: 0 });
              const current = latest.listings.find((item) => item.id === listing.id);
              if (!current) throw new Error("listing not found");
              form.reset(defaults(current));
            }
          : undefined
      }
    >
      <div className="grid gap-4 sm:grid-cols-2">
        <form.AppField name="channel">{(f) => <f.TextField label={fields.channel.title} disabled={listing !== undefined} />}</form.AppField>
        <form.AppField name="channel_app">{(f) => <f.TextField label={fields.channel_app.title} />}</form.AppField>
        <form.AppField name="price_source">
          {(f) => <f.SelectField label={fields.price_source.title} options={enumOptions(billingPriceSourceMeta)} />}
        </form.AppField>
        <form.AppField name="status">
          {(f) => <f.SelectField label={fields.status.title} options={enumOptions(billingListingStatusMeta)} />}
        </form.AppField>
      </div>
      <form.AppField name="external_ref" mode="array">
        {(f) => (
          <f.ArrayField label={fields.external_ref.title} itemLabel="标识" createItem={() => ({ key: "", value: "" })}>
            {(index) => (
              <div className="grid gap-4 sm:grid-cols-2">
                <form.AppField name={`external_ref[${index}].key`}>{(child) => <child.TextField label="标识名" />}</form.AppField>
                <form.AppField name={`external_ref[${index}].value`}>{(child) => <child.TextField label="标识值" />}</form.AppField>
              </div>
            )}
          </f.ArrayField>
        )}
      </form.AppField>
      <form.Subscribe selector={(state) => state.values.price_source}>
        {(source) => (
          <form.AppField name="prices" mode="array">
            {(f) => (
              <f.ArrayField
                label={fields.prices.title}
                itemLabel="价格"
                max={fields.prices.max}
                disabled={source === "channel"}
                description={source === "channel" ? "渠道定价时请到店家的渠道后台修改；这里的价格只是参考。" : undefined}
                createItem={() => ({ currency: "CNY", amount_cents: "" })}
              >
                {(index) => (
                  <div className="grid gap-4 sm:grid-cols-2">
                    <form.AppField name={`prices[${index}].currency`}>
                      {(child) => <child.TextField label="币种" placeholder="CNY" disabled={source === "channel"} />}
                    </form.AppField>
                    <form.AppField name={`prices[${index}].amount_cents`}>
                      {(child) => <child.MoneyField label="金额" disabled={source === "channel"} />}
                    </form.AppField>
                  </div>
                )}
              </f.ArrayField>
            )}
          </form.AppField>
        )}
      </form.Subscribe>
      <div className="grid gap-4 sm:grid-cols-2">
        <form.AppField name="starts_at">{(f) => <f.DateTimeField label={fields.starts_at.title} />}</form.AppField>
        <form.AppField name="ends_at">{(f) => <f.DateTimeField label={fields.ends_at.title} />}</form.AppField>
        <form.AppField name="sort">{(f) => <f.NumberField label={fields.sort.title} />}</form.AppField>
      </div>
      <div className="grid gap-4 sm:grid-cols-2">
        <form.AppField name="audience.min_version">{(f) => <f.TextField label="最低版本" />}</form.AppField>
        <form.AppField name="audience.max_version">{(f) => <f.TextField label="最高版本" />}</form.AppField>
      </div>
      {(
        [
          ["audience.platforms", "平台（空表示不限）"],
          ["audience.os", "宿主系统（空表示不限）"],
          ["audience.regions", "地区（空表示不限）"],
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
    </FormDialog>
  );
}
