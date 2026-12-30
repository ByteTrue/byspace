import { useMemo, useCallback, type MouseEvent } from "react";
import { Gauge, GripVertical, Pin, PinOff, RefreshCw } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "@/ui/button";
import { Badge } from "@/ui/badge";
import { cn } from "cn";
import { Spinner } from "@/ui/spinner";
import { DaemonRpcError } from "@/rpc/error";
import { SortableList, type SortableItemProps } from "@/widgets/sortable-list";
import { useUsageView, type UsageView, type UsageCardModel } from "./usage-view";

export function UsageBar({ percent, host = false }: { percent: number; host?: boolean }) {
  const style = useMemo(() => ({ width: `${Math.min(100, Math.max(0, percent))}%` }), [percent]);
  return (
    <span className="block h-1 overflow-hidden rounded-full bg-muted">
      <span
        className={cn("block h-full rounded-full", host ? "bg-status-success" : "bg-primary")}
        style={style}
      />
    </span>
  );
}

function UsageCard({
  card,
  state,
  sort,
  host = false,
}: {
  card: UsageCardModel;
  state: UsageView;
  sort?: SortableItemProps;
  host?: boolean;
}) {
  const { t, i18n } = useTranslation();
  const { report, view, rows, canRefresh } = card;
  const { refresh } = state;
  const toggle = useCallback(
    (event: MouseEvent<HTMLButtonElement>) => state.toggle(event.currentTarget.value),
    [state],
  );
  const fetchedAt = report.status === "available" ? report.fetchedAt : null;
  const freshness = fetchedAt
    ? t("usage.updated", { time: new Date(fetchedAt).toLocaleString(i18n.language) })
    : null;
  const accountLabel = report.accountLabel ?? view.sourceLabel;
  return (
    <section
      ref={sort?.nodeRef}
      style={sort?.style}
      data-testid={`usage-source-${report.sourceId}`}
      className={cn(
        "flex min-w-0 shrink-0 flex-col gap-2 rounded-xl border bg-card p-3 text-card-foreground",
        host && "group/usage-card gap-3 rounded-md bg-muted/25 p-4",
      )}
    >
      <UsageCardHeader
        card={card}
        host={host}
        sort={sort}
        refresh={refresh}
        freshness={freshness}
      />
      {host ? <UsageSourceError refresh={refresh} sourceId={report.sourceId} /> : null}
      {view.failure ? (
        <p className="text-xs text-muted-foreground">
          {view.failure} {view.staleHint}
        </p>
      ) : null}
      {rows.map((row) => {
        const pinned = state.selected.includes(row.key);
        return (
          <div key={row.id} className="flex items-center gap-2">
            <div className="min-w-0 flex-1 space-y-1">
              <div className="flex flex-wrap items-baseline justify-between gap-x-2 text-xs wrap-anywhere">
                <span>{row.label}</span>
                <strong className="font-medium tabular-nums">{row.value}</strong>
              </div>
              {row.percent !== null ? <UsageBar percent={row.percent} host={host} /> : null}
              {row.hint ? (
                <p className="text-xs text-muted-foreground">
                  {t("usage.reset", { time: row.hint })}
                </p>
              ) : null}
            </div>
            {sort && row.pinnable ? (
              <Button
                size="icon-sm"
                variant="ghost"
                className="max-md:size-10"
                aria-pressed={pinned}
                disabled={state.saving}
                aria-label={t(pinned ? "usage.unpin" : "usage.pin", {
                  name: `${report.displayName} · ${row.label}, ${row.value}`,
                })}
                value={row.key}
                onClick={toggle}
              >
                {pinned ? <PinOff /> : <Pin />}
              </Button>
            ) : null}
          </div>
        );
      })}
      {(host && accountLabel) || fetchedAt ? (
        <div
          className={cn(
            "text-xs text-muted-foreground",
            host && "flex flex-wrap items-center justify-between gap-1",
          )}
        >
          {host && accountLabel ? <span>{accountLabel}</span> : null}
          {fetchedAt ? (
            <time dateTime={fetchedAt} className={cn(host && canRefresh && "ml-auto md:hidden")}>
              {freshness}
            </time>
          ) : null}
        </div>
      ) : null}
    </section>
  );
}

function UsageCardHeader({
  card,
  sort,
  host,
  refresh,
  freshness,
}: {
  card: UsageCardModel;
  sort?: SortableItemProps;
  host: boolean;
  refresh: UsageView["refresh"];
  freshness: string | null;
}) {
  const { t } = useTranslation();
  const { report, view, canRefresh } = card;
  const { mutate } = refresh;
  const refreshSource = useCallback(() => mutate(report.sourceId), [mutate, report.sourceId]);
  const refreshing =
    refresh.isPending && (!refresh.variables || refresh.variables === report.sourceId);
  return (
    <div className="flex items-center gap-2">
      {sort ? (
        <Button
          variant="ghost"
          size="icon-sm"
          ref={sort.handle.ref}
          {...sort.handle.attributes}
          {...sort.handle.listeners}
          aria-label={t("usage.reorder", { name: report.displayName })}
          className={cn(
            "-ml-1 cursor-grab touch-none text-muted-foreground",
            host &&
              "[@media(hover:hover)]:opacity-0 group-hover/usage-card:opacity-100 group-focus-within/usage-card:opacity-100 focus-visible:opacity-100",
          )}
        >
          <GripVertical />
        </Button>
      ) : null}
      <div className="min-w-0 flex-1 wrap-anywhere">
        {host ? (
          <div className="flex flex-wrap items-center gap-2">
            <Gauge aria-hidden className="size-4 text-muted-foreground" />
            <h3 className="font-medium">{report.displayName}</h3>
            {view.planLabel ? <Badge variant="secondary">{view.planLabel}</Badge> : null}
          </div>
        ) : (
          <>
            <h3 className="font-medium">{report.displayName}</h3>
            <p className="text-xs text-muted-foreground">
              {[report.accountLabel ?? view.sourceLabel ?? report.agentId, view.planLabel]
                .filter(Boolean)
                .join(" · ")}
            </p>
          </>
        )}
      </div>
      {canRefresh ? (
        <Button
          variant="ghost"
          size="icon-sm"
          aria-label={t("settings.providers.detail.accountRefresh")}
          title={host ? (freshness ?? t("settings.providers.detail.accountRefresh")) : undefined}
          disabled={refresh.isPending}
          onClick={refreshSource}
        >
          {refreshing ? <Spinner /> : <RefreshCw />}
        </Button>
      ) : null}
    </div>
  );
}

function cardId(card: UsageCardModel) {
  return card.report.id;
}

function isAccessDenied(error: unknown) {
  return error instanceof DaemonRpcError && error.code === "access_denied";
}

function UsageSourceError({
  refresh,
  sourceId,
}: {
  refresh: UsageView["refresh"];
  sourceId: string;
}) {
  const { t } = useTranslation();
  if (!refresh.isError || refresh.variables !== sourceId) return null;
  return (
    <p role="alert" className="text-xs text-destructive">
      {t(
        isAccessDenied(refresh.error)
          ? "usage.refreshDenied"
          : "settings.providers.detail.accountRefreshFailed",
      )}
    </p>
  );
}

export function UsageCards({
  state,
  agent = false,
  host = false,
}: {
  state: UsageView;
  agent?: boolean;
  host?: boolean;
}) {
  const { t } = useTranslation();
  const { query, refresh } = state;
  const cards = useMemo(() => {
    if (!host) return state.cards;
    const showable = new Set(
      state.sources.filter(({ canShow }) => canShow).map(({ report }) => report.id),
    );
    return state.cards.filter(({ report }) => showable.has(report.id));
  }, [host, state.cards, state.sources]);
  let emptyMessage = agent ? "usage.noAgent" : "usage.empty";
  if (host && !state.sources.some(({ canShow }) => canShow)) emptyMessage = "usage.noReports";
  const { refetch } = query;
  const retry = useCallback(() => void refetch(), [refetch]);
  const reorder = useCallback((next: UsageCardModel[]) => state.reorder(next.map(cardId)), [state]);
  const render = useCallback(
    (card: UsageCardModel, sort: SortableItemProps) => (
      <UsageCard card={card} sort={sort} state={state} host={host} />
    ),
    [state, host],
  );
  if (!state.connected)
    return (
      <p
        role="status"
        className={cn(
          "text-sm text-muted-foreground",
          host && "rounded-xl border bg-card p-4 text-center",
        )}
      >
        {t("usage.disconnected")}
      </p>
    );
  if (query.isError)
    return (
      <div role="alert">
        {t(
          host && isAccessDenied(query.error)
            ? "usage.readDenied"
            : "settings.providers.detail.accountRefreshFailed",
        )}{" "}
        <Button variant="outline" onClick={retry} disabled={query.isFetching}>
          {t(host ? "usage.retry" : "settings.providers.detail.accountRefresh")}
        </Button>
      </div>
    );
  if (state.loading) return <Spinner />;
  return (
    <>
      {state.settingsError ? (
        <p role="alert">{t("settings.providers.detail.accountVisibilityFailed")}</p>
      ) : null}
      {refresh.isError && (!host || refresh.variables == null) ? (
        <p role="alert">{t("settings.providers.detail.accountRefreshFailed")}</p>
      ) : null}
      {!cards.length ? (
        <p
          className={cn(
            "text-sm text-muted-foreground",
            host && "rounded-xl border bg-card p-4 text-center",
          )}
        >
          {t(emptyMessage)}
        </p>
      ) : null}
      {agent ? (
        cards.map((card) => <UsageCard key={card.report.id} card={card} state={state} />)
      ) : (
        <SortableList items={cards} getId={cardId} onReorder={reorder} render={render} />
      )}
    </>
  );
}

export function AgentReports({ serverId, agentId }: { serverId: string; agentId: string }) {
  const state = useUsageView(serverId, agentId);
  return <UsageCards state={state} agent />;
}
