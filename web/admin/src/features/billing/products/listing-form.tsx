import { useQuery, useQueryClient } from "@tanstack/react-query";
import type { z } from "zod";

import { billingListingStatusMeta, billingListingUpdateRequestMeta, billingPriceSourceMeta } from "@/api/meta.gen";
import { useAppForm } from "@/components/form";
import { InfoTip } from "@/components/info-tip";
import { FormDialog, useDialog } from "@/components/overlay";
import { Button } from "@/components/ui/button";
import { toast } from "@/components/ui/toast";
import { enumOptions } from "@/lib/enum-options";
import { centsToYuan } from "@/lib/money";

import { billingChannelsQuery, billingProductQuery, type Channel, type Listing, useSaveListing } from "../queries";
import { listingTips, osOptions, platformOptions, regionOptions } from "./help";

const schema = billingListingUpdateRequestMeta.form;
const fields = billingListingUpdateRequestMeta.fields;
type FormValue = z.input<typeof schema>;

// fitChannel 换渠道时带出这个渠道要求的价格来源、渠道商品标识和可用币种，旧渠道填的内容不保留。
function fitChannel(value: FormValue, ch: Channel): FormValue {
  return {
    ...value,
    channel: ch.name,
    channel_app: ch.requires_app ? value.channel_app : "",
    price_source: ch.price_source,
    external_ref: ch.ref_keys.map((key) => ({ key, value: value.external_ref?.find((r) => r.key === key)?.value ?? "" })),
    prices: ch.price_source === "channel" ? [] : [{ currency: ch.currencies[0] ?? "CNY", amount_cents: "" }],
  };
}

function defaults(listing?: Listing): FormValue {
  return {
    channel: listing?.channel ?? "",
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
    prices: listing ? (listing.prices ?? []).map((p) => ({ currency: p.currency, amount_cents: centsToYuan(p.amount_cents) })) : [],
    version: listing?.version ?? 1,
  };
}

const priceSourceLabels: Record<string, string> = billingPriceSourceMeta.labels;

export function ListingFormDialog({ productId, productKind, listing }: { productId: string; productKind: string; listing?: Listing }) {
  const dialog = useDialog();
  const save = useSaveListing();
  const queryClient = useQueryClient();
  const { data: channels } = useQuery(billingChannelsQuery());
  const usable = (channels?.items ?? []).filter((c) => c.product_kinds.includes(productKind as Channel["product_kinds"][number]));
  const form = useAppForm({
    defaultValues: defaults(listing),
    validators: { onSubmit: schema },
    onSubmit: async ({ value }) => {
      const body = schema.parse(value);
      await save.mutateAsync({ id: listing?.id, productId, body });
      dialog.close();
      toast.add({ title: listing ? "上架项已保存" : "上架项已添加" });
    },
  });
  // 换渠道时逐个改字段，不用 form.reset：reset 会换掉表单的默认值，下一次渲染又被改回来。
  const applyChannel = (ch: Channel) => {
    const fit = fitChannel(form.state.values, ch);
    form.setFieldValue("channel", fit.channel);
    form.setFieldValue("channel_app", fit.channel_app);
    form.setFieldValue("price_source", fit.price_source);
    form.setFieldValue("external_ref", fit.external_ref);
    form.setFieldValue("prices", fit.prices);
  };
  const reset = (l?: Listing) => {
    form.reset(defaults(l));
    if (!l && usable.length === 1) applyChannel(usable[0]);
  };
  return (
    <FormDialog
      trigger={<Button variant={listing ? "outline" : "default"}>{listing ? "编辑" : "添加上架项"}</Button>}
      title={listing ? "编辑上架项" : "添加上架项"}
      description="设置这个商品在哪里卖、卖多少钱、给哪些用户看。"
      submitText="保存"
      form={form}
      open={dialog.open}
      onOpenChange={dialog.onOpenChange}
      onOpen={() => reset(listing)}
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
      {channels && usable.length === 0 && (
        <p className="rounded-md border border-amber-300 bg-amber-50 p-3 text-sm text-amber-900">
          目前没有能卖这种商品类型的支付渠道。例如订阅只能通过 Apple 应用内购买销售。
        </p>
      )}
      <form.Subscribe selector={(state) => state.values.channel}>
        {(name) => {
          const ch = channels?.items.find((c) => c.name === name);
          return (
            <>
              <div className="grid gap-4 sm:grid-cols-2">
                <form.AppField name="channel">
                  {(f) => (
                    <f.SelectField
                      label={fields.channel.title}
                      tip={listingTips.channel}
                      options={usable.map((c) => ({ value: c.name, label: c.enabled ? c.title : `${c.title}（未开通）` }))}
                      disabled={listing !== undefined}
                      onChange={(v) => {
                        const next = usable.find((c) => c.name === v);
                        if (next) applyChannel(next);
                      }}
                    />
                  )}
                </form.AppField>
                <form.AppField name="status">
                  {(f) => (
                    <f.SelectField label={fields.status.title} tip={listingTips.status} options={enumOptions(billingListingStatusMeta)} />
                  )}
                </form.AppField>
              </div>
              {ch && (
                <p className="flex items-center gap-1.5 text-sm text-muted-foreground">
                  价格：{priceSourceLabels[ch.price_source]}
                  {ch.price_source === "channel" && "，请在渠道后台设置价格"}
                  <InfoTip label="价格的说明">{listingTips.priceSource}</InfoTip>
                </p>
              )}
              {ch?.requires_app && (
                <form.AppField name="channel_app">
                  {(f) => <f.TextField label="App 标识（Bundle ID）" tip={listingTips.channelApp} placeholder="com.example.app" />}
                </form.AppField>
              )}
              <form.Subscribe selector={(state) => state.values.external_ref ?? []}>
                {(refs) =>
                  refs.map((r, index) => (
                    <form.AppField key={r.key} name={`external_ref[${index}].value`}>
                      {(f) => (
                        <f.TextField
                          label={r.key === "productId" ? "App Store 产品 ID" : `渠道商品标识（${r.key}）`}
                          tip={listingTips.storeProductId}
                          placeholder="com.example.pro.monthly"
                        />
                      )}
                    </form.AppField>
                  ))
                }
              </form.Subscribe>
              {ch && ch.price_source === "merchant" && (
                <form.AppField name="prices" mode="array">
                  {(f) => (
                    <f.ArrayField
                      label={fields.prices.title}
                      tip={listingTips.prices}
                      itemLabel="价格"
                      max={Math.min(fields.prices.max ?? 20, ch.currencies.length)}
                      createItem={() => ({
                        currency: ch.currencies.find((c) => !form.state.values.prices?.some((p) => p.currency === c)) ?? "",
                        amount_cents: "",
                      })}
                    >
                      {(index) => (
                        <div className="grid gap-4 sm:grid-cols-2">
                          <form.AppField name={`prices[${index}].currency`}>
                            {(child) => <child.SelectField label="币种" options={ch.currencies.map((c) => ({ value: c, label: c }))} />}
                          </form.AppField>
                          <form.AppField name={`prices[${index}].amount_cents`}>
                            {(child) => <child.MoneyField label="金额" />}
                          </form.AppField>
                        </div>
                      )}
                    </f.ArrayField>
                  )}
                </form.AppField>
              )}
            </>
          );
        }}
      </form.Subscribe>
      <div className="grid gap-4 sm:grid-cols-2">
        <form.AppField name="starts_at">
          {(f) => <f.DateTimeField label={fields.starts_at.title} tip={listingTips.startsAt} placeholder="不限" />}
        </form.AppField>
        <form.AppField name="ends_at">
          {(f) => <f.DateTimeField label={fields.ends_at.title} tip={listingTips.endsAt} placeholder="不限" />}
        </form.AppField>
        <form.AppField name="sort">{(f) => <f.NumberField label="显示顺序" tip={listingTips.sort} />}</form.AppField>
      </div>
      <div className="space-y-4 rounded-lg border p-4">
        <span className="flex items-center gap-1.5 text-sm font-medium">
          给哪些用户看
          <InfoTip label="可见范围的说明">{listingTips.audience}</InfoTip>
        </span>
        <form.AppField name="audience.platforms" mode="array">
          {(f) => <f.TagsField label="端" tip={listingTips.platforms} suggestions={platformOptions} />}
        </form.AppField>
        <form.AppField name="audience.regions" mode="array">
          {(f) => (
            <f.TagsField label="地区" tip={listingTips.regions} suggestions={regionOptions} normalize={(v) => v.trim().toUpperCase()} />
          )}
        </form.AppField>
        <div className="grid gap-4 sm:grid-cols-2">
          <form.AppField name="audience.min_version">
            {(f) => <f.TextField label="最低版本" tip={listingTips.versions} placeholder="不限，如 2.0.0" />}
          </form.AppField>
          <form.AppField name="audience.max_version">
            {(f) => <f.TextField label="最高版本" tip={listingTips.versions} placeholder="不限" />}
          </form.AppField>
        </div>
        <form.AppField name="audience.os" mode="array">
          {(f) => <f.TagsField label="小程序所在系统" tip={listingTips.os} suggestions={osOptions} />}
        </form.AppField>
      </div>
    </FormDialog>
  );
}
