import { ArrowDown } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import type { ChatMessage } from "./types";
import { MessageBubble } from "./MessageBubble";

export function MessageList({
  messages,
  isLoading,
  lang = "uk",
  onFeedback,
}: {
  messages: ChatMessage[];
  isLoading: boolean;
  lang?: "uk" | "en";
  onFeedback: (id: string, feedback: 1 | -1) => void;
}) {
  const feed = useRef<HTMLDivElement>(null);
  const following = useRef(true);
  const [away, setAway] = useState(false);
  const count = useRef(0);

  useEffect(() => {
    const scrollArea = feed.current?.closest(".cb-main");
    if (!scrollArea) return;
    const onScroll = () => {
      following.current =
        scrollArea.scrollHeight -
          scrollArea.scrollTop -
          scrollArea.clientHeight <
        100;
      setAway(!following.current);
    };
    scrollArea.addEventListener("scroll", onScroll, { passive: true });
    const resize = new ResizeObserver(onScroll);
    resize.observe(scrollArea);
    return () => {
      resize.disconnect();
      scrollArea.removeEventListener("scroll", onScroll);
    };
  }, []);

  useEffect(() => {
    const scrollArea = feed.current?.closest(".cb-main");
    if (scrollArea && (following.current || messages.length !== count.current))
      scrollArea.scrollTop = scrollArea.scrollHeight;
    count.current = messages.length;
  }, [messages, isLoading]);

  return (
    <>
      <div
        ref={feed}
        className="cb-messages"
        role="log"
        aria-live="polite"
        aria-label={
          lang === "uk" ? "Діалог з Kafedra.AI" : "Conversation with Kafedra.AI"
        }
      >
        {messages.map((message) => (
          <MessageBubble
            key={message.id}
            message={message}
            lang={lang}
            onFeedback={onFeedback}
          />
        ))}
      </div>
      {away && (
        <div className="cb-jump-slot">
          <button
            className="cb-jump"
            onClick={() => {
              const area = feed.current?.closest(".cb-main");
              if (area) {
                area.scrollTop = area.scrollHeight;
                following.current = true;
                setAway(false);
              }
            }}
          >
            <ArrowDown size={14} />
            {lang === "uk" ? "До останнього повідомлення" : "Latest message"}
          </button>
        </div>
      )}
    </>
  );
}
