import { useMemo, useCallback, type MouseEvent } from "react";
import { GripVertical, Pin, PinOff, RefreshCw } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "@/ui/button";
import { Spinner } from "@/ui/spinner";
import { SortableList, type SortableItemProps } from "@/widgets/sortable-list";
import { useUsageView, type UsageView, type UsageCardModel } from "./usage-view";

export function UsageBar({ percent }: { percent: number }) {
  const style = useMemo(() => ({ width: `${Math.min(100, Math.max(0, percent))}%` }), [percent]);
  return (
    <span className="block h-1 overflow-hidden rounded-full bg-muted">
      <span className="block h-full rounded-full bg-primary" style={style} />
    </span>
  );
}

function UsageCard({
  card,
  state,
  sort,
}: {
  card: UsageCardModel;
  state: UsageView;
  sort?: SortableItemProps;
}) {
  const { t, i18n } = useTranslation();
  const { report, view, rows, canRefresh } = card;
  const { refresh } = state;
  const { mutate } = refresh;
  const refreshSource = useCallback(() => mutate(report.sourceId), [mutate, report.sourceId]);
  const toggle = useCallback(
    (event: MouseEvent<HTMLButtonElement>) => state.toggle(event.currentTarget.value),
    [state],
  );
  const refreshing =
    refresh.isPending && (!refresh.variables || refresh.variables === report.sourceId);
  return (
    <section
      ref={sort?.nodeRef}
      style={sort?.style}
      data-testid={`usage-source-${report.sourceId}`}
      className="flex min-w-0 shrink-0 flex-col gap-2 rounded-xl border bg-card p-3 text-card-foreground"
    >
      <div className="flex items-center gap-2">
        {sort ? (
          <Button
            variant="ghost"
            size="icon-sm"
            ref={sort.handle.ref}
            {...sort.handle.attributes}
            {...sort.handle.listeners}
            aria-label={t("usage.reorder", { name: report.displayName })}
            className="-ml-1 cursor-grab touch-none text-muted-foreground"
          >
            <GripVertical />
          </Button>
        ) : null}
        <div className="min-w-0 flex-1 wrap-anywhere">
          <h3 className="font-medium">{report.displayName}</h3>
          <p className="text-xs text-muted-foreground">
            {[report.accountLabel ?? view.sourceLabel ?? report.agentId, view.planLabel]
              .filter(Boolean)
              .join(" · ")}
          </p>
        </div>
        {canRefresh ? (
          <Button
            variant="ghost"
            size="icon-sm"
            aria-label={t("settings.providers.detail.accountRefresh")}
            disabled={refresh.isPending}
            onClick={refreshSource}
          >
            {refreshing ? <Spinner /> : <RefreshCw />}
          </Button>
        ) : null}
      </div>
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
              {row.percent !== null ? <UsageBar percent={row.percent} /> : null}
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
      {report.status === "available" && report.fetchedAt ? (
        <time dateTime={report.fetchedAt} className="text-xs text-muted-foreground">
          {t("usage.updated", { time: new Date(report.fetchedAt).toLocaleString(i18n.language) })}
        </time>
      ) : null}
    </section>
  );
}

function cardId(card: UsageCardModel) {
  return card.report.id;
}

export function UsageCards({ state, agent = false }: { state: UsageView; agent?: boolean }) {
  const { t } = useTranslation();
  const { cards, query, refresh } = state;
  const { refetch } = query;
  const retry = useCallback(() => void refetch(), [refetch]);
  const reorder = useCallback((next: UsageCardModel[]) => state.reorder(next.map(cardId)), [state]);
  const render = useCallback(
    (card: UsageCardModel, sort: SortableItemProps) => (
      <UsageCard card={card} sort={sort} state={state} />
    ),
    [state],
  );
  if (!state.connected) return <p>{t("usage.disconnected")}</p>;
  if (query.isError)
    return (
      <div role="alert">
        {t("settings.providers.detail.accountRefreshFailed")}{" "}
        <Button variant="outline" onClick={retry}>
          {t("settings.providers.detail.accountRefresh")}
        </Button>
      </div>
    );
  if (state.loading) return <Spinner />;
  return (
    <>
      {state.settingsError ? (
        <p role="alert">{t("settings.providers.detail.accountVisibilityFailed")}</p>
      ) : null}
      {refresh.isError ? (
        <p role="alert">{t("settings.providers.detail.accountRefreshFailed")}</p>
      ) : null}
      {!cards.length ? (
        <p className="text-sm text-muted-foreground">
          {t(agent ? "usage.noAgent" : "usage.empty")}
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
