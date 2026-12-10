import { type QueryClient, keepPreviousData, queryOptions, useMutation, useQueryClient } from "@tanstack/react-query";
import type { z } from "zod";

import { api } from "@/api/client";
import { call } from "@/api/errors";
import {
  listBillingIssuesMeta,
  listBillingNotificationsMeta,
  listBillingOrdersMeta,
  listBillingProductsMeta,
  listBillingPromotionsMeta,
  listBillingRedeemBatchesMeta,
  listBillingRefundsMeta,
  listBillingSubscriptionsMeta,
  listBillingUserAwardsMeta,
  listBillingUserBucketsMeta,
} from "@/api/meta.gen";
import type { components } from "@/api/schema";
import { dayRange } from "@/lib/format";

export type Grant = components["schemas"]["BillingGrant"];
export type Product = components["schemas"]["BillingProduct"];
export type ProductSummary = components["schemas"]["BillingProductSummary"];
export type Channel = components["schemas"]["BillingChannel"];
export type Listing = components["schemas"]["BillingListing"];
export type ProductOption = components["schemas"]["BillingProductOption"];
export type ProductStatus = components["schemas"]["BillingProductStatus"];
export type ProductKind = components["schemas"]["BillingProductKind"];
export type Capabilities = components["schemas"]["BillingCapabilities"];
export type CapabilityRef = components["schemas"]["BillingCapabilityRef"];
export type ProductFilters = z.output<typeof listBillingProductsMeta.search>;

export const billingProductsQuery = (filters: ProductFilters) => {
  const query = { ...filters, page: filters.page ?? 1, size: listBillingProductsMeta.pageSize };
  return queryOptions({
    queryKey: ["billing", "products", query],
    queryFn: () => call(api.GET("/billing/products", { params: { query } })),
    placeholderData: keepPreviousData,
  });
};

export const billingProductQuery = (id: string) =>
  queryOptions({
    queryKey: ["billing", "products", "detail", id],
    queryFn: () => call(api.GET("/billing/products/{id}", { params: { path: { id } } })),
  });

// billingChannelsQuery 是已实现的支付渠道、显示名和各自的能力：配置上架项时据此选择渠道、带出要填的字段，
// 其它页面据此显示渠道名。登录即可读取。
export const billingChannelsQuery = () =>
  queryOptions({
    queryKey: ["billing", "channels"],
    queryFn: () => call(api.GET("/billing/channels")),
    staleTime: 5 * 60 * 1000,
  });

// billingDefinitionsQuery 是开发在代码里登记的功能、额度、档位组、计量项和试用/优惠条件：配置时只能从中选择，
// 各页面据此把名字显示成名称。登录即可读取，发版才会变。
export const billingDefinitionsQuery = () =>
  queryOptions({
    queryKey: ["billing", "definitions"],
    queryFn: () => call(api.GET("/billing/definitions")),
    staleTime: 5 * 60 * 1000,
  });

// billingProductOptionsQuery 是表单里选商品用的商品：传 ids 时把这些 ID 换成名称，否则按 q、状态、类型、档位组筛选后取
// 最新的 20 个。登录即可读取，没有商品页权限的员工也能选商品。
export type ProductOptionFilter = { status?: ProductStatus[]; kind?: ProductKind[]; tier_group?: string };
export const billingProductOptionsQuery = ({ q, ids, ...filter }: { q?: string; ids?: readonly string[] } & ProductOptionFilter) => {
  const query = { q: q || undefined, ids: ids?.length ? [...ids].sort().join(",") : undefined, ...filter };
  return queryOptions({
    queryKey: ["billing", "product-options", query],
    queryFn: () => call(api.GET("/billing/product-options", { params: { query } })),
    placeholderData: keepPreviousData,
    enabled: ids === undefined || ids.length > 0,
  });
};

// billingCapabilitiesQuery 是每个登记的名字被哪些商品、优惠、计量项引用（「业务能力」页）。
export const billingCapabilitiesQuery = () =>
  queryOptions({
    queryKey: ["billing", "capabilities"],
    queryFn: () => call(api.GET("/billing/capabilities")),
  });

export const billingMetersQuery = () =>
  queryOptions({
    queryKey: ["billing", "meters"],
    queryFn: () => call(api.GET("/billing/meters")),
  });

export const billingMeterQuery = (code: string) =>
  queryOptions({
    queryKey: ["billing", "meters", "detail", code],
    queryFn: () => call(api.GET("/billing/meters/{code}", { params: { path: { code } } })),
  });

export function useBillingMutation<V, R>(fn: (value: V) => Promise<R>, handlesErrors?: readonly string[]) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: fn,
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ["billing"] }),
    meta: { handlesErrors },
  });
}

export const useSaveProduct = () =>
  useBillingMutation(
    ({ id, body }: { id?: string; body: components["schemas"]["BillingProductInput"] & { version?: number } }) => {
      if (id) {
        const version = body.version ?? 1;
        return call(api.PATCH("/billing/products/{id}", { params: { path: { id } }, body: { ...body, version } }));
      }
      const { version: _, ...create } = body;
      return call(api.POST("/billing/products", { body: create }));
    },
    ["product_conflict"],
  );

export const useSaveListing = () =>
  useBillingMutation(
    ({
      id,
      productId,
      body,
    }: {
      id?: string;
      productId: string;
      body: components["schemas"]["BillingListingInput"] & { version?: number };
    }) => {
      if (id) {
        const version = body.version ?? 1;
        return call(api.PATCH("/billing/listings/{id}", { params: { path: { id } }, body: { ...body, version } }));
      }
      const { version: _, ...create } = body;
      return call(api.POST("/billing/products/{id}/listings", { params: { path: { id: productId } }, body: create }));
    },
    ["listing_conflict"],
  );

export const useCreateRate = (code: string) =>
  useBillingMutation((body: components["schemas"]["BillingRateCreateRequest"]) =>
    call(api.POST("/billing/meters/{code}/rates", { params: { path: { code } }, body })),
  );

export type Order = components["schemas"]["BillingOrder"];
export type Refund = components["schemas"]["BillingRefund"];
export type Issue = components["schemas"]["BillingIssue"];
export type Notification = components["schemas"]["BillingNotification"];
export type OrderFilters = z.output<typeof listBillingOrdersMeta.search>;
export type RefundFilters = z.output<typeof listBillingRefundsMeta.search>;
export type IssueFilters = z.output<typeof listBillingIssuesMeta.search>;
export type NotificationFilters = z.output<typeof listBillingNotificationsMeta.search>;

export const billingOrdersQuery = (filters: OrderFilters) => {
  const { created_at_from, created_at_to, ...rest } = filters;
  const range = dayRange(created_at_from, created_at_to);
  const query = {
    ...rest,
    created_at_from: range.from,
    created_at_to: range.to,
    page: filters.page ?? 1,
    size: listBillingOrdersMeta.pageSize,
  };
  return queryOptions({
    queryKey: ["billing", "orders", query],
    queryFn: () => call(api.GET("/billing/orders", { params: { query } })),
    placeholderData: keepPreviousData,
  });
};

export const billingOrderQuery = (id: string) =>
  queryOptions({
    queryKey: ["billing", "orders", "detail", id],
    queryFn: () => call(api.GET("/billing/orders/{id}", { params: { path: { id } } })),
  });

export const billingRefundsQuery = (filters: RefundFilters) => {
  const { created_at_from, created_at_to, ...rest } = filters;
  const range = dayRange(created_at_from, created_at_to);
  const query = {
    ...rest,
    created_at_from: range.from,
    created_at_to: range.to,
    page: filters.page ?? 1,
    size: listBillingRefundsMeta.pageSize,
  };
  return queryOptions({
    queryKey: ["billing", "refunds", query],
    queryFn: () => call(api.GET("/billing/refunds", { params: { query } })),
    placeholderData: keepPreviousData,
  });
};

export const billingRefundQuery = (id: string) =>
  queryOptions({
    queryKey: ["billing", "refunds", "detail", id],
    queryFn: () => call(api.GET("/billing/refunds/{id}", { params: { path: { id } } })),
  });

export const billingIssuesQuery = (filters: IssueFilters) => {
  const query = { ...filters, page: filters.page ?? 1, size: listBillingIssuesMeta.pageSize };
  return queryOptions({
    queryKey: ["billing", "issues", query],
    queryFn: () => call(api.GET("/billing/issues", { params: { query } })),
    placeholderData: keepPreviousData,
  });
};

export const billingNotificationsQuery = (filters: NotificationFilters) => {
  const query = { ...filters, page: filters.page ?? 1, size: listBillingNotificationsMeta.pageSize };
  return queryOptions({
    queryKey: ["billing", "notifications", query],
    queryFn: () => call(api.GET("/billing/notifications", { params: { query } })),
    placeholderData: keepPreviousData,
  });
};

export const billingNotificationQuery = (id: string) =>
  queryOptions({
    queryKey: ["billing", "notifications", "detail", id],
    queryFn: () => call(api.GET("/billing/notifications/{id}", { params: { path: { id } } })),
  });

export const useSyncOrder = () =>
  useBillingMutation((id: string) => call(api.POST("/billing/orders/{id}/sync", { params: { path: { id } } })));

export type Subscription = components["schemas"]["BillingSubscription"];
export type SubscriptionFilters = z.output<typeof listBillingSubscriptionsMeta.search>;

export const billingSubscriptionsQuery = (filters: SubscriptionFilters) => {
  const { expires_at_from, expires_at_to, ...rest } = filters;
  const range = dayRange(expires_at_from, expires_at_to);
  const query = {
    ...rest,
    expires_at_from: range.from,
    expires_at_to: range.to,
    page: filters.page ?? 1,
    size: listBillingSubscriptionsMeta.pageSize,
  };
  return queryOptions({
    queryKey: ["billing", "subscriptions", query],
    queryFn: () => call(api.GET("/billing/subscriptions", { params: { query } })),
    placeholderData: keepPreviousData,
  });
};

export const billingSubscriptionQuery = (id: string) =>
  queryOptions({
    queryKey: ["billing", "subscriptions", "detail", id],
    queryFn: () => call(api.GET("/billing/subscriptions/{id}", { params: { path: { id } } })),
  });

export const useSyncSubscription = () =>
  useBillingMutation((id: string) => call(api.POST("/billing/subscriptions/{id}/sync", { params: { path: { id } } })));

export const useCreateRefund = () =>
  useBillingMutation(({ id, key, body }: { id: string; key: string; body: components["schemas"]["BillingRefundCreateRequest"] }) =>
    call(api.POST("/billing/orders/{id}/refunds", { params: { path: { id }, header: { "Idempotency-Key": key } }, body })),
  );

export const useSyncRefund = () =>
  useBillingMutation((id: string) => call(api.POST("/billing/refunds/{id}/sync", { params: { path: { id } } })));

export const useResolveIssue = () =>
  useBillingMutation(({ id, resolution }: { id: string; resolution: string }) =>
    call(api.POST("/billing/issues/{id}/resolve", { params: { path: { id } }, body: { resolution } })),
  );

export const useRetryNotification = () =>
  useBillingMutation((id: string) => call(api.POST("/billing/notifications/{id}/retry", { params: { path: { id } } })));

export type Award = components["schemas"]["BillingAward"];
export type Bucket = components["schemas"]["BillingBucket"];
export type BucketFilters = z.output<typeof listBillingUserBucketsMeta.search>;
export type AwardFilters = z.output<typeof listBillingUserAwardsMeta.search>;

export const billingUserEntitlementsQuery = (id: string) =>
  queryOptions({
    queryKey: ["billing", "users", id, "entitlements"],
    queryFn: () => call(api.GET("/billing/users/{id}/entitlements", { params: { path: { id } } })),
  });

export const billingUserQuotaQuery = (id: string) =>
  queryOptions({
    queryKey: ["billing", "users", id, "quota"],
    queryFn: () => call(api.GET("/billing/users/{id}/quota", { params: { path: { id } } })),
  });

export const billingUserBucketsQuery = (id: string, filters: BucketFilters) => {
  const query = { ...filters, page: filters.page ?? 1, size: listBillingUserBucketsMeta.pageSize };
  return queryOptions({
    queryKey: ["billing", "users", id, "buckets", query],
    queryFn: () => call(api.GET("/billing/users/{id}/buckets", { params: { path: { id }, query } })),
  });
};

export const billingUserAwardsQuery = (id: string, filters: AwardFilters) => {
  const query = { ...filters, page: filters.page ?? 1, size: listBillingUserAwardsMeta.pageSize };
  return queryOptions({
    queryKey: ["billing", "users", id, "awards", query],
    queryFn: () => call(api.GET("/billing/users/{id}/awards", { params: { path: { id }, query } })),
  });
};

export const billingUserUsagesQuery = (id: string, cursor?: string) =>
  queryOptions({
    queryKey: ["billing", "users", id, "usages", cursor],
    queryFn: () => call(api.GET("/billing/users/{id}/usages", { params: { path: { id }, query: { cursor, limit: 20 } } })),
  });

export const useCreateAward = () =>
  useBillingMutation(({ key, body }: { key: string; body: components["schemas"]["BillingAwardCreateRequest"] }) =>
    call(api.POST("/billing/awards", { params: { header: { "Idempotency-Key": key } }, body })),
  );

export const useRevokeAward = () =>
  useBillingMutation(({ id, reason }: { id: string; reason: string }) =>
    call(api.POST("/billing/awards/{id}/revoke", { params: { path: { id } }, body: { reason } })),
  );

export const useRevokeBucket = () =>
  useBillingMutation(({ id, reason }: { id: string; reason: string }) =>
    call(api.POST("/billing/buckets/{id}/revoke", { params: { path: { id } }, body: { reason } })),
  );

export type Promotion = components["schemas"]["BillingPromotion"];
export type PromotionFilters = z.output<typeof listBillingPromotionsMeta.search>;
export type RedeemBatchDetail = components["schemas"]["BillingRedeemBatchDetail"];
export type RedeemBatchCreateResponse = components["schemas"]["BillingRedeemBatchCreateResponse"];
export type RedeemCode = components["schemas"]["BillingRedeemCode"];
export type RedeemBatchFilters = z.output<typeof listBillingRedeemBatchesMeta.search>;

export const billingPromotionsQuery = (filters: PromotionFilters) => {
  const query = { ...filters, page: filters.page ?? 1, size: listBillingPromotionsMeta.pageSize };
  return queryOptions({
    queryKey: ["billing", "promotions", query],
    queryFn: () => call(api.GET("/billing/promotions", { params: { query } })),
    placeholderData: keepPreviousData,
  });
};

export const billingPromotionQuery = (id: string) =>
  queryOptions({
    queryKey: ["billing", "promotions", "detail", id],
    queryFn: () => call(api.GET("/billing/promotions/{id}", { params: { path: { id } } })),
  });

export const useSavePromotion = () =>
  useBillingMutation(
    ({ id, body }: { id?: string; body: components["schemas"]["BillingPromotionInput"] & { version?: number } }) => {
      if (id) {
        const version = body.version ?? 1;
        return call(api.PATCH("/billing/promotions/{id}", { params: { path: { id } }, body: { ...body, version } }));
      }
      const { version: _, ...create } = body;
      return call(api.POST("/billing/promotions", { body: create }));
    },
    ["promotion_conflict"],
  );

export type Trial = components["schemas"]["BillingTrial"];

// billingTrialsQuery 是全部免费试用（每个档位组最多一份启用的），带级别和领取人数。
export const billingTrialsQuery = () =>
  queryOptions({
    queryKey: ["billing", "trials"],
    queryFn: () => call(api.GET("/billing/trials")),
  });

export const billingTrialQuery = (id: string) =>
  queryOptions({
    queryKey: ["billing", "trials", "detail", id],
    queryFn: () => call(api.GET("/billing/trials/{id}", { params: { path: { id } } })),
  });

// refreshTrial 直接读库取回一份免费试用，同时写回列表里的那一行：编辑表单的内容来自列表的这一行，
// 冲突后只更新详情的缓存，列表一重新渲染，表单的默认值又变回旧版本。
export async function refreshTrial(queryClient: QueryClient, id: string) {
  const latest = await queryClient.fetchQuery({ ...billingTrialQuery(id), staleTime: 0 });
  queryClient.setQueryData(
    billingTrialsQuery().queryKey,
    (list) => list && { ...list, items: list.items.map((t) => (t.id === id ? latest : t)) },
  );
  return latest;
}

export const useSaveTrial = () =>
  useBillingMutation(
    ({ id, body }: { id?: string; body: components["schemas"]["BillingTrialInput"] & { version?: number } }) => {
      if (id) {
        const version = body.version ?? 1;
        return call(api.PATCH("/billing/trials/{id}", { params: { path: { id } }, body: { ...body, version } }));
      }
      const { version: _, ...create } = body;
      return call(api.POST("/billing/trials", { body: create }));
    },
    ["trial_conflict"],
  );

export const billingRedeemBatchesQuery = (filters: RedeemBatchFilters) => {
  const query = { ...filters, page: filters.page ?? 1, size: listBillingRedeemBatchesMeta.pageSize };
  return queryOptions({
    queryKey: ["billing", "redeem", query],
    queryFn: () => call(api.GET("/billing/redeem-batches", { params: { query } })),
    placeholderData: keepPreviousData,
  });
};

export const billingRedeemBatchQuery = (id: string) =>
  queryOptions({
    queryKey: ["billing", "redeem", "detail", id],
    queryFn: () => call(api.GET("/billing/redeem-batches/{id}", { params: { path: { id } } })),
  });

export const useCreateRedeemBatch = () =>
  useBillingMutation(({ key, body }: { key: string; body: components["schemas"]["BillingRedeemBatchCreateRequest"] }) =>
    call(api.POST("/billing/redeem-batches", { params: { header: { "Idempotency-Key": key } }, body })),
  );

export const useVoidRedeemBatch = () =>
  useBillingMutation(({ id, body }: { id: string; body: components["schemas"]["BillingRedeemVoidRequest"] }) =>
    call(api.POST("/billing/redeem-batches/{id}/void", { params: { path: { id } }, body })),
  );

export const useLookupRedeemCode = () =>
  useBillingMutation((body: components["schemas"]["BillingRedeemLookupRequest"]) =>
    call(api.POST("/billing/redeem-codes/lookup", { body })),
  );

export const useVoidRedeemCode = () =>
  useBillingMutation(({ hash, body }: { hash: string; body: components["schemas"]["BillingRedeemVoidRequest"] }) =>
    call(api.POST("/billing/redeem-codes/{hash}/void", { params: { path: { hash } }, body })),
  );
