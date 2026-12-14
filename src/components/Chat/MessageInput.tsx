import { useEffect, useRef, type KeyboardEvent } from "react";
import { ArrowUp, Square } from "lucide-react";
import type { Language } from "./api";

export function MessageInput({
  value,
  onChange,
  onSubmit,
  isLoading,
  language,
  blocked = false,
  onStop,
}: {
  value: string;
  onChange: (value: string) => void;
  onSubmit: () => void;
  isLoading: boolean;
  language: Language;
  blocked?: boolean;
  onStop: () => void;
}) {
  const input = useRef<HTMLTextAreaElement>(null);
  const uk = language === "uk";
  useEffect(() => {
    if (input.current) {
      input.current.style.height = "auto";
      input.current.style.height = `${Math.min(input.current.scrollHeight, 140)}px`;
    }
  }, [value]);
  const keyDown = (event: KeyboardEvent<HTMLTextAreaElement>) => {
    if (
      event.key === "Enter" &&
      !event.shiftKey &&
      !event.nativeEvent.isComposing
    ) {
      event.preventDefault();
      if (value.trim() && value.length <= 500 && !isLoading && !blocked)
        onSubmit();
    }
  };
  return (
    <div className="cb-input-area">
      <div className={`cb-input-wrapper ${value ? "has-value" : ""}`}>
        <label htmlFor="cb-message-input" className="cb-input-label">
          {uk ? "ТВОЄ ЗАПИТАННЯ" : "YOUR QUESTION"}
        </label>
        <textarea
          ref={input}
          id="cb-message-input"
          className="cb-input"
          rows={1}
          maxLength={500}
          value={value}
          onChange={(event) => onChange(event.target.value)}
          onKeyDown={keyDown}
          placeholder={
            uk ? "Що хочеш дізнатися?" : "What would you like to know?"
          }
          aria-label={uk ? "Твоє запитання" : "Your question"}
          aria-describedby="cb-char-count"
          disabled={blocked}
        />
        <div className="cb-input-bottom">
          <span className="cb-input-shortcut">
            {uk ? "Enter — надіслати" : "Enter to send"}
            <span> · Shift + Enter ↵</span>
          </span>
          <span
            id="cb-char-count"
            className={`cb-char-count ${value.length > 450 ? "cb-char-count--warning" : ""}`}
          >
            {value.length > 0 ? `${value.length} / 500` : ""}
          </span>
          {isLoading ? (
            <button
              className="cb-stop-btn"
              onClick={onStop}
              aria-label={uk ? "Зупинити відповідь" : "Stop response"}
              title={uk ? "Зупинити" : "Stop"}
            >
              <Square size={13} fill="currentColor" />
            </button>
          ) : (
            <button
              className="cb-send-btn"
              onClick={onSubmit}
              disabled={!value.trim() || value.length > 500 || blocked}
              aria-label={uk ? "Надіслати" : "Send"}
              title={uk ? "Надіслати" : "Send"}
            >
              <ArrowUp size={19} />
            </button>
          )}
        </div>
      </div>
    </div>
  );
}
