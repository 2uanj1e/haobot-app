import type { ApiError, DeviceStatus, LiveCall } from "./api";

type Call = Pick<LiveCall, "state" | "generation"> & Partial<Pick<LiveCall, "onPhone" | "unowned" | "recordId">>;

// Which of the live calls this page shows, and which one its sound belongs to.
export interface Leg {
  d: Pick<DeviceStatus, "id" | "assistant"> & { calls?: Call[] };
  c: Call;
}
interface PageAudio {
  phase: string;
  deviceId: string;
  generation: string;
  had: readonly string[];
}

const onHold = ({ c }: Leg) => c.state === "held";
const connected = ({ c }: Leg) => c.state !== "incoming" && c.state !== "waiting" && c.state !== "held";

// The assistant has one call of its card; another may be on hold there.
export const withAI = ({ d, c }: Leg) => !!d.assistant?.active && (!d.assistant.recordId || !c.recordId || d.assistant.recordId === c.recordId);

// The call whose sound this page plays.
export const isOwn = (audio: PageAudio, { d, c }: Leg) => !!audio.generation && d.id === audio.deviceId && c.generation === audio.generation;

// A call this page answered, dialed or took over, unless an iPhone or the
// assistant has it now. Its sound comes to this page only.
export const isMine = (audio: PageAudio, leg: Leg) => audio.had.includes(leg.c.generation) && !leg.c.onPhone && !withAI(leg);

// The call this page shows. Its own come first, even on hold: an iPhone or the
// assistant may be talking on another card, and that call is not in its hands.
export function shownLeg<T extends Leg>(live: T[], audio: PageAudio): T | undefined {
  const mine = live.filter((leg) => isMine(audio, leg));
  const talking = live.filter(connected);
  const lastHeard = (a: Leg, b: Leg) => audio.had.indexOf(b.c.generation) - audio.had.indexOf(a.c.generation);
  return (
    mine.find((leg) => connected(leg) && isOwn(audio, leg)) ??
    mine.find((leg) => connected(leg) && leg.d.id === audio.deviceId) ??
    mine.find(connected) ??
    mine.filter(onHold).sort(lastHeard)[0] ??
    talking.find((leg) => isOwn(audio, leg)) ??
    talking.find((leg) => !leg.c.onPhone && !withAI(leg)) ??
    talking.find(withAI) ??
    live.find((leg) => onHold(leg) && !leg.c.onPhone) ??
    talking[0] ??
    live.find(onHold)
  );
}

// The other calls on hold, but not those of an iPhone.
export const heldLegs = <T extends Leg>(live: T[], shown: Leg | undefined): T[] => live.filter((leg) => onHold(leg) && !leg.c.onPhone && !withAI(leg) && leg.c.generation !== shown?.c.generation);

// The calls the page can take while it shows one on hold: the assistant's, and
// those the assistant lost, whose callers hear nobody.
export const takeableLegs = <T extends Leg>(live: T[], shown: Leg | undefined): T[] =>
  shown && onHold(shown) ? live.filter((leg) => connected(leg) && (withAI(leg) || !!leg.c.unowned) && leg.c.generation !== shown.c.generation) : [];

// Whether the sound should move to the call shown: one this page had before,
// which the line resumed by itself, or another page did. The gateway may have
// closed the old call's sound before the status says so. While this page acts
// on a call, the status still tells of before.
export function shouldFollow(live: Leg[], shown: Leg | undefined, audio: PageAudio, acting = false): boolean {
  if (acting || shown?.c.state !== "active" || !isMine(audio, shown) || isOwn(audio, shown)) return false;
  // After a reload the sound has to wait for a click.
  if (audio.phase === "idle") return !!audio.deviceId;
  if (audio.phase === "connecting" || !audio.generation || shown.d.id !== audio.deviceId) return false;
  const own = live.find((leg) => isOwn(audio, leg));
  return !own || onHold(own);
}

// Whether the page's sound still has a call: its own one, or one it had before
// on the same card that is about to be resumed. Alone on hold it has none.
export function hasSound(live: Leg[], audio: PageAudio): boolean {
  const own = live.find((leg) => isOwn(audio, leg));
  return live.some((leg) => {
    if (leg.d.id !== audio.deviceId) return false;
    if (!audio.generation) return !onHold(leg); // a dial the status does not name yet
    if (leg === own) return !onHold(leg) && (isMine(audio, leg) || withAI(leg));
    return isMine(audio, leg) && (!own || connected(leg));
  });
}

// Whether answering has to hold or end this call first. Somebody else's call
// on another card is neither in the way nor this page's to touch.
export function inTheWay(ringing: Leg, leg: Leg, audio: PageAudio): boolean {
  return !leg.c.onPhone && (leg.d.id === ringing.d.id || (connected(leg) && isMine(audio, leg)) || withAI(leg));
}

const alsoOnCard = ({ d, c }: Leg): Leg[] => (d.calls ?? []).filter((o) => o.generation !== c.generation).map((o) => ({ d, c: o }));

// Connecting a call puts the one talking on its card on hold. That is not for
// this page to do to an iPhone's call, nor to the assistant's by resuming.
export const phoneTalks = (leg: Leg) => alsoOnCard(leg).some((o) => connected(o) && !!o.c.onPhone);
export const cardTaken = (leg: Leg) => alsoOnCard(leg).some((o) => connected(o) && (!!o.c.onPhone || withAI(o)));

// The gateway said no: 503 is a card that has gone. After a lost reply, or an
// error of a proxy on the way, nobody knows.
export const refused = (e: unknown) => {
  const { status = 0 } = e as Partial<ApiError>;
  return (status >= 400 && status < 500) || status === 503;
};

// leave puts a call on hold or hangs it up for another one. False if it is over
// or somebody else's by now: that must not keep the other one waiting.
export async function leave(request: () => Promise<unknown>) {
  try {
    await request();
    return true;
  } catch (e) {
    if ((e as Error).message === "通话已变化，请刷新后重试") return false;
    throw e;
  }
}

// makeWay puts one call on hold and connects another. When that is refused
// nobody is connected, so the first one comes back.
export async function makeWay(hold: (held: boolean) => Promise<unknown>, connect: () => Promise<unknown>, failed: (e: Error) => void) {
  const held = await leave(() => hold(true));
  try {
    await connect();
  } catch (e) {
    if (held && refused(e)) await hold(false).catch(failed);
    throw e;
  }
}
