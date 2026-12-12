import { keepPreviousData, queryOptions, useMutation, useQueryClient } from "@tanstack/react-query";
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
  listBillingUserMembershipChangesMeta,
  listBillingUserSegmentsMeta,
} from "@/api/meta.gen";
import type { components } from "@/api/schema";
import { dayRange } from "@/lib/format";

export type Product = components["schemas"]["BillingProduct"];
export type ProductSummary = components["schemas"]["BillingProductSummary"];
export type Channel = components["schemas"]["BillingChannel"];
export type Listing = components["schemas"]["BillingListing"];
export type ProductOption = components["schemas"]["BillingProductOption"];
export type ProductStatus = components["schemas"]["BillingProductStatus"];
export type ProductKind = components["schemas"]["BillingProductKind"];
export type CapabilityRef = components["schemas"]["BillingCapabilityRef"];
export type Definitions = components["schemas"]["BillingDefinitions"];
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

// billingChannelsQuery 是已实现的支付渠道、显示名和各自的能力，以及项目的币种：配置上架项时据此选择渠道、带出要填的字段，
// 其它页面据此显示渠道名，价格、减价金额按这个币种显示。登录即可读取。
export const billingChannelsQuery = () =>
  queryOptions({
    queryKey: ["billing", "channels"],
    queryFn: () => call(api.GET("/billing/channels")),
    staleTime: 5 * 60 * 1000,
  });

// billingDefinitionsQuery 是开发在代码里登记的会员级别、资格条件、端和系统：配置时只能从中选择，
// 各页面据此把名字显示成名称。登录即可读取，发版才会变。
export const billingDefinitionsQuery = () =>
  queryOptions({
    queryKey: ["billing", "definitions"],
    queryFn: () => call(api.GET("/billing/definitions")),
    staleTime: 5 * 60 * 1000,
  });

// billingProductOptionsQuery 是表单里选商品用的商品：传 ids 时把这些 ID 换成名称，否则按 q、状态、类型筛选后取
// 最新的 20 个。登录即可读取，没有商品页权限的员工也能选商品。
export type ProductOptionFilter = { status?: ProductStatus[]; kind?: ProductKind[] };
export const billingProductOptionsQuery = ({ q, ids, ...filter }: { q?: string; ids?: readonly string[] } & ProductOptionFilter) => {
  const query = { q: q || undefined, ids: ids?.length ? [...ids].sort().join(",") : undefined, ...filter };
  return queryOptions({
    queryKey: ["billing", "product-options", query],
    queryFn: () => call(api.GET("/billing/product-options", { params: { query } })),
    placeholderData: keepPreviousData,
    enabled: ids === undefined || ids.length > 0,
  });
};

// billingCapabilitiesQuery 是每个会员级别、资格条件被哪些商品、优惠、免费试用、兑换码批次引用（「业务能力」页）。
export const billingCapabilitiesQuery = () =>
  queryOptions({
    queryKey: ["billing", "capabilities"],
    queryFn: () => call(api.GET("/billing/capabilities")),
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
export type AwardFilters = z.output<typeof listBillingUserAwardsMeta.search>;
export type Segment = components["schemas"]["BillingSegment"];
export type Term = components["schemas"]["BillingTerm"];
export type MembershipChange = components["schemas"]["BillingMembershipChange"];

// billingUserMembershipQuery 是用户现在的会员（用户详情的「会员」页签）；全部时段、变动记录、授予记录各自分页。
export const billingUserMembershipQuery = (id: string) =>
  queryOptions({
    queryKey: ["billing", "users", id, "membership"],
    queryFn: () => call(api.GET("/billing/users/{id}/membership", { params: { path: { id } } })),
  });

export type UserSegmentFilters = z.output<typeof listBillingUserSegmentsMeta.search>;
export type UserChangeFilters = z.output<typeof listBillingUserMembershipChangesMeta.search>;

export const billingUserSegmentsQuery = (id: string, filters: UserSegmentFilters) => {
  const query = { ...filters, page: filters.page ?? 1, size: listBillingUserSegmentsMeta.pageSize };
  return queryOptions({
    queryKey: ["billing", "users", id, "segments", query],
    placeholderData: keepPreviousData,
    queryFn: () => call(api.GET("/billing/users/{id}/membership-segments", { params: { path: { id }, query } })),
  });
};

export const billingUserChangesQuery = (id: string, filters: UserChangeFilters) => {
  const query = { ...filters, page: filters.page ?? 1, size: listBillingUserMembershipChangesMeta.pageSize };
  return queryOptions({
    queryKey: ["billing", "users", id, "changes", query],
    placeholderData: keepPreviousData,
    queryFn: () => call(api.GET("/billing/users/{id}/membership-changes", { params: { path: { id }, query } })),
  });
};

export const billingUserAwardsQuery = (id: string, filters: AwardFilters) => {
  const query = { ...filters, page: filters.page ?? 1, size: listBillingUserAwardsMeta.pageSize };
  return queryOptions({
    queryKey: ["billing", "users", id, "awards", query],
    placeholderData: keepPreviousData,
    queryFn: () => call(api.GET("/billing/users/{id}/awards", { params: { path: { id }, query } })),
  });
};

export const useCreateAward = () =>
  useBillingMutation(({ key, body }: { key: string; body: components["schemas"]["BillingAwardCreateRequest"] }) =>
    call(api.POST("/billing/awards", { params: { header: { "Idempotency-Key": key } }, body })),
  );

export const useRevokeAward = () =>
  useBillingMutation(({ id, reason }: { id: string; reason: string }) =>
    call(api.POST("/billing/awards/{id}/revoke", { params: { path: { id } }, body: { reason } })),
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

// PROMOTION_PRODUCT_ERRORS 是保存优惠时归到“适用商品”的错误：选了会员卡以外的商品（旧数据或接口直调）。
export const PROMOTION_PRODUCT_ERRORS = ["promotion_product_not_card"] as const;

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
    ["promotion_conflict", ...PROMOTION_PRODUCT_ERRORS],
  );

export type Trial = components["schemas"]["BillingTrial"];

// billingTrialQuery 是全项目唯一的一份免费试用设置，带领取人数。
export const billingTrialQuery = () =>
  queryOptions({
    queryKey: ["billing", "trial"],
    queryFn: () => call(api.GET("/billing/trial")),
  });

export const useSaveTrial = () =>
  useBillingMutation(
    (body: components["schemas"]["BillingTrialSaveRequest"]) => call(api.PUT("/billing/trial", { body })),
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
