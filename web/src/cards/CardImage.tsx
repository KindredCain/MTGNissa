import { useState } from "react";
import type { DTO } from "../api/client";
import { Icon } from "../ui/Icon";
import styles from "./cards.module.css";

export function CardImagePlaceholder({ name }: { name: string }) {
  return (
    <div
      className={styles.placeholder}
      role="img"
      aria-label={`${name}，暂无卡图`}
    >
      <Icon name="sparkles" size={46} />
    </div>
  );
}

export function CardImage({
  images,
  name,
  back = false,
  className = "",
}: {
  images: DTO<"CardImagesResponse">;
  name: string;
  back?: boolean;
  className?: string;
}) {
  const urls =
    back && images.has_distinct_back ? images.back_urls : images.front_urls;
  return (
    <div className={`${styles.image} ${className}`}>
      <ImageCandidates key={JSON.stringify(urls)} urls={urls} name={name} />
    </div>
  );
}

function ImageCandidates({ urls, name }: { urls: string[]; name: string }) {
  const [index, setIndex] = useState(0);
  const url = urls[index];
  if (!url) return <CardImagePlaceholder name={name} />;
  return (
    <img
      key={url}
      src={url}
      alt={name}
      loading="lazy"
      decoding="async"
      draggable={false}
      onError={() =>
        setIndex((current) => (current === index ? current + 1 : current))
      }
    />
  );
}
