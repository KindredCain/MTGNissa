import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";
import { CardImage } from "./CardImage";

afterEach(cleanup);

describe("card image candidates", () => {
  const images = {
    front_urls: [
      "https://images.example/first.webp",
      "https://images.example/second.jpg",
    ],
    back_urls: [
      "https://images.example/back.webp",
      "https://images.example/back.jpg",
    ],
    has_distinct_back: true,
  };

  it("tries candidates in order and shows a placeholder when all fail", () => {
    const { container } = render(<CardImage images={images} name="测试卡" />);
    expect(screen.getByRole("img")).toHaveAttribute(
      "src",
      images.front_urls[0],
    );
    expect(screen.getByRole("img")).toHaveAttribute("loading", "lazy");
    fireEvent.error(screen.getByRole("img"));
    expect(screen.getByRole("img")).toHaveAttribute(
      "src",
      images.front_urls[1],
    );
    fireEvent.error(screen.getByRole("img"));
    expect(
      screen.getByRole("img", { name: "测试卡，暂无卡图" }),
    ).toBeInTheDocument();
    expect(container.querySelector("img")).toBeNull();
  });

  it("keeps progress on rerender and resets for another face or candidate list", () => {
    const { rerender } = render(<CardImage images={images} name="测试卡" />);
    fireEvent.error(screen.getByRole("img"));
    rerender(
      <CardImage
        images={{ ...images, front_urls: [...images.front_urls] }}
        name="测试卡"
      />,
    );
    expect(screen.getByRole("img")).toHaveAttribute(
      "src",
      images.front_urls[1],
    );
    rerender(<CardImage images={images} name="测试卡" back />);
    expect(screen.getByRole("img")).toHaveAttribute("src", images.back_urls[0]);
    fireEvent.error(screen.getByRole("img"));
    expect(screen.getByRole("img")).toHaveAttribute("src", images.back_urls[1]);
    rerender(
      <CardImage
        images={{ ...images, back_urls: ["https://images.example/new.jpg"] }}
        name="新卡"
        back
      />,
    );
    expect(screen.getByRole("img")).toHaveAttribute(
      "src",
      "https://images.example/new.jpg",
    );
  });

  it("shows a placeholder for an empty list and uses the front for a shared image", () => {
    const { rerender } = render(
      <CardImage
        images={{ front_urls: [], back_urls: [], has_distinct_back: false }}
        name="缺图卡"
      />,
    );
    expect(
      screen.getByRole("img", { name: "缺图卡，暂无卡图" }),
    ).toBeInTheDocument();
    rerender(
      <CardImage
        images={{ ...images, back_urls: [], has_distinct_back: false }}
        name="共图卡"
        back
      />,
    );
    expect(screen.getByRole("img")).toHaveAttribute(
      "src",
      images.front_urls[0],
    );
  });
});
