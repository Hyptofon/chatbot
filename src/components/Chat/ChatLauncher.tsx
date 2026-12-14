import { lazy, Suspense, useEffect, useRef, useState } from "react";
import { ArrowUpRight, MessageSquare } from "lucide-react";
import "./launcher.css";

const ChatApp = lazy(() => import("./ChatApp"));

export default function ChatLauncher() {
  const dialog = useRef<HTMLDialogElement>(null);
  const trigger = useRef<HTMLElement | null>(null);
  const [pastHero, setPastHero] = useState(false);
  const [opened, setOpened] = useState(false);
  const [question, setQuestion] = useState("");
  const [requestId, setRequestId] = useState(0);

  useEffect(() => {
    const hero = document.querySelector(".hero-actions");
    const observer = new IntersectionObserver(([entry]) =>
      setPastHero(entry.boundingClientRect.bottom < 0),
    );
    if (hero) observer.observe(hero);
    const show = (button: HTMLElement, question: string) => {
      trigger.current = button;
      setQuestion(question);
      setOpened(true);
      setRequestId((value) => value + 1);
      dialog.current?.showModal();
      document.body.style.overflow = "hidden";
    };
    const open = (event: MouseEvent) => {
      const button = (event.target as Element).closest<HTMLElement>(
        "[data-open-chat]",
      );
      if (button) show(button, button.dataset.question ?? "");
    };
    const form = document.querySelector<HTMLFormElement>(".preview-input");
    const transfer = (event: SubmitEvent) => {
      event.preventDefault();
      const input = form?.querySelector("input");
      if (input) show(input, input.value.trim());
    };
    form?.addEventListener("submit", transfer);
    document.addEventListener("click", open);
    return () => {
      form?.removeEventListener("submit", transfer);
      observer.disconnect();
      document.removeEventListener("click", open);
      document.body.style.overflow = "";
    };
  }, []);

  const close = () => dialog.current?.close();
  const afterClose = () => {
    // Keep the mounted conversation so closing a panel never interrupts an answer.
    document.body.style.overflow = "";
    trigger.current?.focus();
  };

  return (
    <>
      <button
        className="floating-chat"
        hidden={!pastHero}
        data-open-chat
        aria-label="Відкрити чат Kafedra.AI"
      >
        <MessageSquare size={19} />
        <span>Запитай Kafedra.AI</span>
        <ArrowUpRight size={17} />
      </button>
      <dialog
        ref={dialog}
        className="chat-dialog"
        aria-label="Чат Kafedra.AI"
        onClose={afterClose}
        onClick={(event) => {
          if (event.target === event.currentTarget) close();
        }}
      >
        <div className="chat-panel">
          {opened && (
            <Suspense
              fallback={
                <div className="chat-loading" role="status">
                  Відкриваємо Kafedra.AI…
                </div>
              }
            >
              <ChatApp
                embedded
                initialQuestion={question}
                requestId={requestId}
                onClose={close}
              />
            </Suspense>
          )}
        </div>
      </dialog>
    </>
  );
}
