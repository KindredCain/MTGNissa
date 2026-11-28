import { useEffect, useId, useRef, useState, type CSSProperties } from "react";
import { createPortal } from "react-dom";
import {
  keepPreviousData,
  infiniteQueryOptions,
  useInfiniteQuery,
  useMutation,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { useForm } from "react-hook-form";
import { zodResolver } from "@hookform/resolvers/zod";
import { z } from "zod";
import { useStore } from "zustand";
import { api, ApiError, type DTO } from "../api/client";
import { Modal, validation_error } from "../ui/feedback";
import { LoadMore } from "../ui/controls";
import { context_card } from "./model";
import { get_contexts, type EditingSession } from "./contexts";
import type { EditorStore } from "./store";
import { CardImage } from "../cards/CardImage";
import { CardFaceText } from "../cards/CardTextPreview";
import styles from "./decks.module.css";
import { useHoverPreview, usePreviewBounds } from "../ui/preview";
const quantity_schema = z.object({
  quantity: z.number().int().min(1).max(4294967295),
});
function candidate_options(
  deck_id: string,
  submitted: { q: string; exact: boolean; revision: number } | null,
) {
  return infiniteQueryOptions({
    queryKey: [
      "deck_candidates",
      deck_id,
      submitted?.q,
      submitted?.exact,
      submitted?.revision,
    ],
    initialPageParam: null as string | null,
    queryFn: ({ pageParam, signal }) =>
      api.get(
        "/api/v1/decks/{deck_id}/cards/search",
        {
          q: submitted?.q,
          exact: submitted?.exact,
          cursor: pageParam ?? undefined,
        },
        { path: { deck_id }, signal },
      ),
    getNextPageParam: (last) => last.next_cursor ?? undefined,
  });
}
export function AddCards({
  deck_id,
  session,
  editor,
  close,
}: {
  deck_id: string;
  session: EditingSession;
  editor: EditorStore;
  close: () => void;
}) {
  const client = useQueryClient(),
    preview_scope = useId(),
    search_gate = useRef(false),
    pending_search = useRef<ReturnType<typeof candidate_options> | null>(null),
    revision = useRef(0),
    open_timer = useRef<ReturnType<typeof setTimeout> | null>(null),
    close_timer = useRef<ReturnType<typeof setTimeout> | null>(null);
  const [searching, setSearching] = useState(false);
  const [preview_revision, setPreviewRevision] = useState(0);
  const adding = useStore(session.tasks, (state) =>
    state.items.some((task) => task.kind === "add"),
  );
  const [modal_root, setModalRoot] = useState<HTMLDivElement | null>(null);
  const [input, setInput] = useState(""),
    [suggestion, setSuggestion] = useState(""),
    [show, setShow] = useState(false),
    [submitted, setSubmitted] = useState<{
      q: string;
      exact: boolean;
      revision: number;
    } | null>(null),
    [scroll_root, setScrollRoot] = useState<HTMLDivElement | null>(null);
  const {
    value: preview,
    show: show_preview,
    keep: keep_preview,
    leave: hide_preview,
    hide: hide_bubble,
  } = useHoverPreview<{
    item: DTO<"DeckCandidateResponse">;
    anchor: HTMLElement;
  }>();
  useEffect(
    () => () => {
      if (open_timer.current !== null) clearTimeout(open_timer.current);
      pending_search.current = null;
      void client.cancelQueries({ queryKey: ["deck_candidates", deck_id] });
      client.removeQueries({
        queryKey: ["deck_candidate_preview", preview_scope],
      });
    },
    [client, deck_id, preview_scope],
  );
  function cancel_open() {
    if (open_timer.current !== null) clearTimeout(open_timer.current);
    open_timer.current = null;
  }
  function open_preview(
    item: DTO<"DeckCandidateResponse">,
    anchor: HTMLElement,
  ) {
    if (search_gate.current) return;
    cancel_open();
    keep_preview();
    if (preview?.anchor === anchor) return;
    open_timer.current = setTimeout(() => {
      open_timer.current = null;
      show_preview({ item, anchor });
    }, 300);
  }
  function leave_preview() {
    cancel_open();
    hide_preview();
  }
  function dismiss_preview() {
    cancel_open();
    hide_bubble();
  }
  const list = useInfiniteQuery({
    queryKey: [
      "deck_candidates",
      deck_id,
      submitted?.q,
      submitted?.exact,
      submitted?.revision,
    ],
    initialPageParam: null as string | null,
    enabled: submitted !== null,
    placeholderData: keepPreviousData,
    queryFn: ({ pageParam, signal }) =>
      api.get(
        "/api/v1/decks/{deck_id}/cards/search",
        {
          q: submitted?.q,
          exact: submitted?.exact,
          cursor: pageParam ?? undefined,
        },
        { path: { deck_id }, signal },
      ),
    getNextPageParam: (last) => last.next_cursor ?? undefined,
  });
  useEffect(() => {
    const id = setTimeout(() => setSuggestion(input.trim()), 250);
    return () => clearTimeout(id);
  }, [input]);
  useEffect(() => cancel_suggestion_close, []);
  function cancel_suggestion_close() {
    if (close_timer.current !== null) clearTimeout(close_timer.current);
    close_timer.current = null;
  }
  const enough =
    (suggestion.match(/[A-Za-z]/g)?.length ?? 0) >= 3 ||
    (suggestion.match(/\p{Script=Han}/gu)?.length ?? 0) >= 2;
  const suggestions = useQuery({
    queryKey: ["deck_suggestions", deck_id, suggestion],
    enabled: enough && show,
    queryFn: ({ signal }) =>
      api.get(
        "/api/v1/decks/{deck_id}/cards/name_suggestions",
        { q: suggestion },
        { path: { deck_id }, signal },
      ),
  });
  async function submit(q: string, exact = false) {
    if (search_gate.current) return;
    search_gate.current = true;
    setSearching(true);
    setShow(false);
    const next = { q: q.trim(), exact, revision: ++revision.current };
    void client.cancelQueries({ queryKey: ["deck_candidates", deck_id] });
    const options = candidate_options(deck_id, next);
    pending_search.current = options;
    dismiss_preview();
    client.removeQueries({
      queryKey: ["deck_candidate_preview", preview_scope],
    });
    setPreviewRevision(next.revision);
    try {
      await client.fetchInfiniteQuery(options);
      if (pending_search.current !== options) return;
      setSubmitted(next);
      scroll_root?.scrollTo({ top: 0 });
    } catch {
      /* QueryCache reports the failure; keep the previous accepted results. */
    } finally {
      if (pending_search.current === options) {
        pending_search.current = null;
        search_gate.current = false;
        setSearching(false);
      }
    }
  }
  return (
    <Modal
      open
      title="增加卡牌"
      className={styles.addModal}
      close={() => {
        if (!session.has_tasks) close();
      }}
      close_disabled={adding}
      close_label="×"
      content_ref={setModalRoot}
    >
      <form
        className={styles.addTools}
        onSubmit={(event) => {
          event.preventDefault();
          submit(input);
        }}
      >
        <div
          className={styles.addSearchField}
          onFocus={cancel_suggestion_close}
          onBlur={(event) => {
            if (event.currentTarget.contains(event.relatedTarget)) return;
            cancel_suggestion_close();
            close_timer.current = setTimeout(() => {
              close_timer.current = null;
              setShow(false);
            }, 150);
          }}
        >
          <svg
            className={styles.addSearchIcon}
            viewBox="0 0 24 24"
            fill="none"
            stroke="currentColor"
            strokeWidth="1.7"
            aria-hidden="true"
          >
            <circle cx="10.5" cy="10.5" r="6.5" />
            <path d="m16 16 5 5" />
          </svg>
          <input
            value={input}
            maxLength={512}
            placeholder="输入卡牌名称"
            aria-label="搜索加入卡组的卡牌"
            autoComplete="off"
            onChange={(event) => {
              setInput(event.target.value);
              setShow(true);
            }}
            onFocus={() => setShow(true)}
          />
          {show &&
            enough &&
            suggestion === input.trim() &&
            !!suggestions.data?.items.length && (
              <div className={styles.suggestions}>
                {suggestions.data.items.map((item) => (
                  <button
                    type="button"
                    key={item.printed_name}
                    onPointerDown={(event) => event.preventDefault()}
                    onClick={() => {
                      setInput(item.printed_name);
                      submit(item.printed_name, true);
                    }}
                  >
                    {item.printed_name}
                  </button>
                ))}
              </div>
            )}
        </div>
        <button disabled={searching}>搜索</button>
        <span>
          已加载{" "}
          {list.data?.pages.reduce(
            (count, page) => count + page.items.length,
            0,
          ) ?? 0}{" "}
          张
        </span>
      </form>
      <div
        className={styles.results}
        ref={setScrollRoot}
        onKeyDownCapture={(event) => {
          if (event.key === "Escape") dismiss_preview();
        }}
      >
        {list.data?.pages
          .flatMap((page) => page.items)
          .map((item, index) => (
            <Candidate
              key={`${item.printing_uuid}:${index}`}
              item={item}
              deck_id={deck_id}
              session={session}
              editor={editor}
              onPreview={(anchor) => open_preview(item, anchor)}
              onLeave={leave_preview}
            />
          ))}
        <LoadMore
          failed={list.isFetchNextPageError}
          has_more={!!list.hasNextPage && !list.isPlaceholderData && !searching}
          loading={list.isFetching}
          root={scroll_root}
          load={() => {
            void list.fetchNextPage();
          }}
        />
      </div>
      {preview &&
        modal_root &&
        createPortal(
          <CandidatePreviewBubble
            deck_id={deck_id}
            key={`${preview_revision}:${preview.item.printing_uuid}`}
            item={preview.item}
            anchor={preview.anchor}
            cache_scope={preview_scope}
            revision={preview_revision}
            base_image={!submitted?.q}
            onPointerEnter={keep_preview}
            onPointerLeave={leave_preview}
            dismiss={dismiss_preview}
          />,
          modal_root,
        )}
    </Modal>
  );
}
function Candidate({
  item,
  deck_id,
  session,
  editor,
  onPreview,
  onLeave,
}: {
  item: DTO<"DeckCandidateResponse">;
  deck_id: string;
  session: EditingSession;
  editor: EditorStore;
  onPreview: (anchor: HTMLElement) => void;
  onLeave: () => void;
}) {
  const client = useQueryClient(),
    gate = useRef(false);
  const task_key = item.oracle_id ?? item.printing_uuid;
  const pending = useStore(session.tasks, (state) =>
    state.items.some((task) => task.kind === "add" && task.key === task_key),
  );
  const form = useForm({
    defaultValues: { quantity: 1 },
    resolver: zodResolver(quantity_schema),
  });
  const add = useMutation({
    mutationFn: (quantity: number) =>
      session.run_task("add", task_key, async () => {
        const oracle_id = item.oracle_id;
        if (!oracle_id)
          throw new ApiError(
            "invalid_response",
            "卡牌缺少逻辑身份，未修改当前卡组。",
          );
        const context = (
          await get_contexts(client, deck_id, session, [oracle_id])
        ).get(oracle_id)!;
        session.assert_active();
        const error = editor
          .getState()
          .add(context_card(context, quantity), quantity);
        if (error) validation_error(error);
      }),
    onSettled: () => {
      gate.current = false;
    },
  });
  return (
    <form
      noValidate
      className={styles.resultRow}
      onPointerEnter={(event) => {
        onPreview(event.currentTarget);
      }}
      onPointerLeave={onLeave}
      onSubmit={(event) => {
        void form.handleSubmit(
          ({ quantity }) => {
            if (gate.current || pending) return;
            gate.current = true;
            add.mutate(quantity);
          },
          () => validation_error("加入数量必须为 1 至 4,294,967,295 的整数。"),
        )(event);
      }}
    >
      <button
        type="button"
        className={styles.resultName}
        onFocus={(event) => {
          onPreview(event.currentTarget);
        }}
        onBlur={onLeave}
        onClick={(event) => {
          onPreview(event.currentTarget);
        }}
      >
        {item.display_name}
      </button>
      <input
        aria-label={`${item.display_name}加入数量`}
        type="number"
        min={1}
        max={4294967295}
        step={1}
        disabled={pending || add.isPending}
        {...form.register("quantity", { valueAsNumber: true })}
      />
      <button type="submit" disabled={pending || add.isPending}>
        {pending || add.isPending ? "加入中" : "加入"}
      </button>
    </form>
  );
}

function CandidatePreviewBubble({
  deck_id,
  item,
  anchor,
  cache_scope,
  revision,
  base_image,
  onPointerEnter,
  onPointerLeave,
  dismiss,
}: {
  deck_id: string;
  item: DTO<"DeckCandidateResponse">;
  anchor: HTMLElement;
  cache_scope: string;
  revision: number;
  base_image: boolean;
  onPointerEnter: () => void;
  onPointerLeave: () => void;
  dismiss: () => void;
}) {
  const { rect, bounds, viewport } = usePreviewBounds(anchor);
  const [element, setElement] = useState<HTMLDivElement | null>(null);
  const [height, setHeight] = useState(340);
  const query = useQuery({
    queryKey: [
      "deck_candidate_preview",
      cache_scope,
      revision,
      item.printing_uuid,
    ],
    // Keep an in-flight request across tooltip mounts; search/modal cleanup
    // removes its query so a late response cannot restore discarded data.
    queryFn: () =>
      api.get(
        "/api/v1/decks/{deck_id}/cards/{printing_uuid}/preview",
        { base_image },
        {
          path: { deck_id, printing_uuid: item.printing_uuid },
        },
      ),
    enabled: !!rect,
    staleTime: Infinity,
    gcTime: Infinity,
    retry: false,
    refetchOnWindowFocus: false,
  });
  useEffect(() => {
    if (!element) return;
    const observer = new ResizeObserver(() => setHeight(element.offsetHeight));
    observer.observe(element);
    return () => observer.disconnect();
  }, [element]);
  if (!rect) return null;
  const max_height = Math.min(480, bounds.bottom - bounds.top);
  if (max_height < 48) return null;
  const width = 440;
  const left =
    rect.right + 12 + width < bounds.right
      ? rect.right + 12
      : Math.max(bounds.left, rect.left - width - 12);
  const top = Math.max(
    bounds.top,
    Math.min(rect.top, bounds.bottom - Math.min(height, max_height)),
  );
  return (
    <div
      ref={setElement}
      role="tooltip"
      data-deck-preview
      className={styles.bubble}
      style={
        {
          left: `calc(50% + ${left - viewport.left - viewport.width / 2}px)`,
          top: `calc(50% + ${top - viewport.top - viewport.height / 2}px)`,
          "--bubble-max-height": `${max_height}px`,
        } as CSSProperties
      }
      onPointerEnter={onPointerEnter}
      onPointerLeave={onPointerLeave}
      onFocusCapture={onPointerEnter}
      onBlurCapture={(event) => {
        if (!event.currentTarget.contains(event.relatedTarget))
          onPointerLeave();
      }}
      onKeyDown={(event) => {
        if (event.key === "Escape") dismiss();
      }}
    >
      <CardImage
        className={styles.deckImage}
        images={
          query.data?.images ?? {
            front_url: null,
            back_url: null,
            has_distinct_back: false,
          }
        }
        name={item.display_name}
      />
      <div className={styles.bubbleText} tabIndex={0} aria-label="卡牌说明">
        {query.data ? (
          <CardFaceText
            faces={query.data.faces}
            distinct_back={query.data.images.has_distinct_back}
            fallback_name={item.display_name}
          />
        ) : query.isPending ? (
          <p role="status">正在加载说明…</p>
        ) : (
          <p>说明加载失败</p>
        )}
      </div>
    </div>
  );
}
