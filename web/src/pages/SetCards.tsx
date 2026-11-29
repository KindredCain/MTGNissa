import { useEffect, useRef, useState } from "react";
import { useQuery, useQueryClient, type QueryKey } from "@tanstack/react-query";
import { Link, useParams } from "react-router";
import { api } from "../api/client";
import { language_name } from "../shared/display-names";
import { PageHeader, pageStyles } from "../app/Layout";
import { CardGrid } from "../cards/CardTile";
import { CardImage } from "../cards/CardImage";
import { useCardBatch } from "../cards/useCardBatch";
import { CardFilters } from "../cards/filters";
import { filter_cards, type Card } from "../cards/model";
import {
  LoadMore,
  SearchInput,
  Skeleton,
  Toolbar,
  useURLState,
} from "../ui/controls";
import styles from "../cards/cards.module.css";
import { Icon } from "../ui/Icon";
export function Component() {
  const set_code = useParams().set_code!,
    client = useQueryClient(),
    pending_search = useRef<QueryKey | null>(null);
  const { params, update } = useURLState(async (next, current) => {
    if (pending_search.current) {
      void client.cancelQueries({
        queryKey: pending_search.current,
        exact: true,
      });
      pending_search.current = null;
    }
    if (next.get("q") === current.get("q")) return;
    const query = {
      set_code,
      language: next.get("language") ?? "",
      q: next.get("q") ?? undefined,
    };
    const key = ["cards", "set", query] as const;
    pending_search.current = key;
    try {
      await client.fetchQuery({
        queryKey: key,
        queryFn: ({ signal }) => api.get("/api/v1/cards", query, { signal }),
      });
    } finally {
      if (pending_search.current === key) pending_search.current = null;
    }
  });
  useEffect(
    () => () => {
      const key = pending_search.current;
      pending_search.current = null;
      if (key) void client.cancelQueries({ queryKey: key, exact: true });
    },
    [client, set_code, params],
  );
  return <SetCards set_code={set_code} params={params} update={update} />;
}
function SetCards({
  set_code,
  params,
  update,
}: {
  set_code: string;
  params: URLSearchParams;
  update: ReturnType<typeof useURLState>["update"];
}) {
  const query = {
    set_code,
    language: params.get("language") ?? "",
    q: params.get("q") ?? undefined,
  };
  const list = useQuery({
    queryKey: ["cards", "set", query],
    queryFn: ({ signal }) => api.get("/api/v1/cards", query, { signal }),
  });
  const cards = filter_cards(list.data?.items ?? [], params);
  return (
    <>
      <PageHeader title="全部卡牌" description="查看全部卡牌" tabs />
      <main className={pageStyles.content} data-card-grid-page>
        <div className={pageStyles.breadcrumb} data-preview-header>
          <Link to="/sets">卡牌中心</Link>
          <Icon name="chevron-right" size={13} />
          <Link to="/sets">全部卡牌</Link>
          <Icon name="chevron-right" size={13} />
          <span>
            {list.data?.set.display_name ?? set_code}（
            {language_name(list.data?.language.code ?? query.language)}）
          </span>
        </div>
        <Toolbar count={`${cards.length} 张卡牌`}>
          <SearchInput
            value={query.q ?? ""}
            placeholder="按卡名关键字搜索"
            onSubmit={(value) => update({ q: value })}
          />
          <CardFilters params={params} update={update} />
        </Toolbar>
        {list.isPending ? (
          <Skeleton cards />
        ) : (
          <SetCardResults
            key={`${set_code}:${params.toString()}`}
            cards={cards}
          />
        )}
      </main>
    </>
  );
}
function SetCardResults({ cards }: { cards: Card[] }) {
  const { visible, grid_ref, show_more } = useCardBatch();
  return (
    <>
      <CardGrid cards={cards.slice(0, visible)} grid_ref={grid_ref} />
      <LoadMore
        loaded_count={Math.min(visible, cards.length)}
        end_label="已显示全部卡牌"
        has_more={visible < cards.length}
        loading={false}
        load={show_more}
      />
    </>
  );
}
export function TokenComponent() {
  const set_code = useParams().set_code!;
  return <Tokens key={set_code} set_code={set_code} />;
}
function Tokens({ set_code }: { set_code: string }) {
  const { visible, grid_ref, show_more } = useCardBatch();
  const list = useQuery({
    queryKey: ["tokens", set_code],
    queryFn: ({ signal }) =>
      api.get("/api/v1/tokens", { set_code }, { signal }),
  });
  return (
    <>
      <PageHeader title="全部卡牌" description="查看全部卡牌" tabs />
      <main
        className={`${pageStyles.content} ${styles.resultsMain}`}
        data-card-grid-page
      >
        <div className={`${pageStyles.breadcrumb} ${styles.resultBreadcrumb}`}>
          <Link to="/sets">全部卡牌</Link>
          <Icon name="chevron-right" size={13} />
          <span>{list.data?.set.display_name ?? set_code}</span>
        </div>
        <div className={`${styles.resultCount} ${styles.tokenCount}`}>
          {list.data?.total ?? 0} 张卡牌
        </div>
        {list.isPending ? (
          <Skeleton cards />
        ) : (
          <div className={styles.grid} ref={grid_ref}>
            {list.data?.items.slice(0, visible).map((item) => (
              <TokenTile key={item.token_uuid} item={item} />
            ))}
          </div>
        )}
        <LoadMore
          loaded_count={Math.min(visible, list.data?.items.length ?? 0)}
          end_label="已显示全部 Token"
          has_more={visible < (list.data?.items.length ?? 0)}
          loading={false}
          load={show_more}
        />
      </main>
    </>
  );
}
function TokenTile({
  item,
}: {
  item: NonNullable<
    Awaited<ReturnType<typeof api.get<"/api/v1/tokens">>>
  >["items"][number];
}) {
  const [back, setBack] = useState(false);
  return (
    <article className={styles.tile}>
      <div className={styles.cardWrap}>
        <CardImage images={item.images} name={item.name} back={back} />
        {item.images.has_distinct_back && (
          <button
            className={styles.flip}
            onClick={() => setBack((current) => !current)}
            aria-label={`翻面：${item.name}`}
          >
            <Icon name="refresh-cw" size={15} />
          </button>
        )}
      </div>
    </article>
  );
}
