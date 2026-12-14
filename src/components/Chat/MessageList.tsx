import { useEffect, useRef } from "react";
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
    };
    scrollArea.addEventListener("scroll", onScroll, { passive: true });
    return () => scrollArea.removeEventListener("scroll", onScroll);
  }, []);

  useEffect(() => {
    const scrollArea = feed.current?.closest(".cb-main");
    if (scrollArea && (following.current || messages.length !== count.current))
      scrollArea.scrollTop = scrollArea.scrollHeight;
    count.current = messages.length;
  }, [messages, isLoading]);

  return (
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
  );
}
