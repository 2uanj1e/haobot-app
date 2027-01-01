import { useId, useRef, useState, type FormEvent } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { Camera } from "lucide-react";
import { api, type Contact } from "../lib/api";
import { Button, Field, Input, Modal, PeerAvatar, Textarea, useToast } from "./ui";

export type ContactDraft = Pick<Contact, "name" | "number" | "note" | "avatar"> & { id?: number };

// AVATAR_PX is the side of the square JPEG a picked photo becomes: sharp at
// the 56px it is shown at, and a few KB, well under the server's limit.
const AVATAR_PX = 192;

// squareJPEG crops a picture to its centre square and shrinks it.
export async function squareJPEG(file: File): Promise<string> {
  const bitmap = await createImageBitmap(file);
  const side = Math.min(bitmap.width, bitmap.height);
  const canvas = document.createElement("canvas");
  canvas.width = canvas.height = AVATAR_PX;
  const ctx = canvas.getContext("2d")!;
  // JPEG has no transparency; a transparent PNG gets a white background.
  ctx.fillStyle = "#fff";
  ctx.fillRect(0, 0, AVATAR_PX, AVATAR_PX);
  ctx.imageSmoothingQuality = "high";
  ctx.drawImage(bitmap, (bitmap.width - side) / 2, (bitmap.height - side) / 2, side, side, 0, 0, AVATAR_PX, AVATAR_PX);
  bitmap.close();
  return canvas.toDataURL("image/jpeg", 0.85);
}

// ContactModal adds a contact to the private phone book, or edits one.
// Names show up across messages, calls and notifications, so every list is
// refreshed after a save.
export function ContactModal({ initial, onClose }: { initial: ContactDraft; onClose: () => void }) {
  const qc = useQueryClient();
  const toast = useToast();
  const [draft, setDraft] = useState(initial);
  // avatar is undefined while the picture is unchanged, a data: URL for a
  // new one and "" to remove it.
  const [avatar, setAvatar] = useState<string | undefined>(undefined);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const picker = useRef<HTMLInputElement>(null);
  const formId = useId();
  const set = (k: "name" | "number" | "note") => (e: { target: { value: string } }) => setDraft({ ...draft, [k]: e.target.value });
  const shown = avatar ?? draft.avatar;
  const changed = avatar !== undefined || draft.name !== initial.name || draft.number !== initial.number || draft.note !== initial.note;

  const pick = async (file: File | undefined) => {
    if (!file) return;
    try {
      setAvatar(await squareJPEG(file));
    } catch {
      toast.error("这张图片打不开，换一张试试");
    }
  };

  const save = async (e: FormEvent) => {
    e.preventDefault();
    if (busy || !draft.name.trim() || !draft.number.trim()) return;
    setBusy(true);
    setError("");
    try {
      const body = { name: draft.name, number: draft.number, note: draft.note, ...(avatar !== undefined && { avatar }) };
      await (draft.id ? api.put(`/api/contacts/${draft.id}`, body) : api.post("/api/contacts", body));
      toast.ok(draft.id ? "联系人已保存" : "已加入通讯录");
      qc.invalidateQueries();
      onClose();
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  return (
    <Modal
      open
      onClose={onClose}
      dirty={changed}
      title={draft.id ? "编辑联系人" : initial.number ? "加入通讯录" : "新建联系人"}
      description={draft.id ? undefined : "存在家里的主机上"}
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            取消
          </Button>
          <Button type="submit" form={formId} variant="primary" loading={busy} disabled={!draft.name.trim() || !draft.number.trim()}>
            保存
          </Button>
        </>
      }
    >
      <form id={formId} onSubmit={save} className="space-y-4">
        <div className="flex flex-col items-center gap-1.5">
          <button type="button" onClick={() => picker.current?.click()} className="rounded-full outline-none focus-visible:ring-2 focus-visible:ring-accent" aria-label={shown ? "换照片" : "添加照片"}>
            {shown ? (
              <PeerAvatar src={shown} size="2xl" />
            ) : (
              <span className="flex size-20 items-center justify-center rounded-full bg-line text-muted">
                <Camera className="size-7" strokeWidth={1.5} />
              </span>
            )}
          </button>
          <div className="flex">
            <Button size="sm" variant="ghost" onClick={() => picker.current?.click()}>
              {shown ? "换照片" : "添加照片"}
            </Button>
            {shown && (
              <Button size="sm" variant="ghost" onClick={() => setAvatar("")}>
                移除照片
              </Button>
            )}
          </div>
          <input
            ref={picker}
            type="file"
            accept="image/*"
            hidden
            onChange={(e) => {
              void pick(e.target.files?.[0]);
              e.target.value = "";
            }}
          />
        </div>
        <Field label="名字">
          <Input value={draft.name} onChange={set("name")} maxLength={64} placeholder="妈妈、房东王先生" />
        </Field>
        <Field label="号码">
          <Input value={draft.number} onChange={set("number")} maxLength={32} inputMode="tel" className="tabular-nums" />
        </Field>
        <Field label="备注">
          <Textarea value={draft.note} onChange={set("note")} maxLength={500} rows={2} />
        </Field>
        {error && (
          <p role="alert" className="text-sm text-bad">
            {error}
          </p>
        )}
      </form>
    </Modal>
  );
}
