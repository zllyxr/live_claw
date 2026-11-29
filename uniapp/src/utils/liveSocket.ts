import type { UserProfile } from "@/types/api";
import { getSession } from "@/utils/session";
import { displayUrl } from "@/utils/url";
import { t } from "@/i18n";
import {
  connectNativeLive,
  disconnectNativeLive,
  onNativeLiveConnection,
  onNativeLiveMessage,
  sendNativeLiveMessage,
  type NativeLiveConnectionState
} from "@/utils/nativeLiveIM";

type SocketMethod =
  | "SendMsg"
  | "SendGift"
  | "SendBarrage"
  | "SystemNot"
  | "KickUser"
  | "ShutUpUser"
  | "setAdmin"
  | "StartEndLive"
  | "disconnect"
  | "requestFans"
  | "BuyGuard"
  | "SendRed"
  | "warning";

export type LiveChatType = "normal" | "system" | "gift" | "enter" | "light" | "redpack";
export type LiveConnectionState = NativeLiveConnectionState;

export interface LiveSocketChat {
  id: string;
  messageID?: string;
  eventID?: string;
  sequence?: number;
  createdAt?: number;
  uid?: string;
  name: string;
  content: string;
  type: LiveChatType;
  badge?: string;
  level?: number;
  vipType?: number;
  guardType?: number;
  liangName?: string;
  anchor?: boolean;
  manager?: boolean;
}

export interface LiveSocketGift {
  uid: string;
  name: string;
  avatar: string;
  giftName: string;
  giftIcon: string;
  effectURL: string;
  orderID: string;
  fromHistory: boolean;
  giftCount: number;
  votes: string;
  raw: Record<string, unknown>;
  chat: LiveSocketChat;
}

export interface LiveSocketEnter {
  user: UserProfile;
  chat: LiveSocketChat;
}

interface LiveSocketOptions {
  liveUid: string;
  stream: string;
  userType?: number;
  guardType?: number;
  isAnchor?: boolean;
  onConnect?: (connected: boolean, state: LiveConnectionState) => void;
  onChat?: (message: LiveSocketChat) => void;
  onGift?: (gift: LiveSocketGift) => void;
  onEnter?: (enter: LiveSocketEnter) => void;
  onLeave?: (uid: string) => void;
  onKick?: (uid: string) => void;
  onShutUp?: (uid: string, content: string) => void;
  onSetAdmin?: (uid: string, action: number) => void;
  onVotes?: (votes: string) => void;
  onLiveEnd?: (reason: string) => void;
  onFakeFans?: (users: UserProfile[]) => void;
  onError?: (message: string) => void;
}

function asRecord(value: unknown) {
  return value && typeof value === "object" ? (value as Record<string, unknown>) : {};
}

function asText(value: unknown, fallback = "") {
  return value === undefined || value === null ? fallback : String(value);
}

function asNumber(value: unknown, fallback = 0) {
  const next = Number(value);
  return Number.isFinite(next) ? next : fallback;
}

function parseRecord(value: unknown) {
  if (typeof value === "string") {
    try {
      return asRecord(JSON.parse(value));
    } catch {
      return {};
    }
  }
  return asRecord(value);
}

function firstMessage(payload: unknown) {
  const data = parseRecord(payload);
  const list = data.msg;
  if (!Array.isArray(list) || !list.length) {
    return undefined;
  }
  return asRecord(list[0]);
}

function ctText(message: Record<string, unknown>) {
  return asText(message.ct || message.ct_zh || message.ct_en);
}

function userNiceName(user?: UserProfile) {
  return asText(user?.user_nicename || user?.user_nickname || user?.userNiceName || t("core.me"));
}

function userVipType(user?: UserProfile) {
  const vip = asRecord(user?.vip);
  return asNumber(vip.type || user?.vip_type, 0);
}

function userLiangName(user?: UserProfile) {
  const liang = asRecord(user?.liang);
  return asText(liang.name || user?.liang_name || user?.liangname || "0");
}

function userAvatar(user?: UserProfile) {
  return displayUrl(asText(user?.avatar_thumb || user?.avatar), "/static/brand/icon-round.webp");
}

function createPayload(message: Record<string, unknown>) {
  return {
    retcode: "000000",
    retmsg: "ok",
    msg: [message]
  };
}

function createChatMessage(message: Record<string, unknown>, type: LiveChatType, content?: string): LiveSocketChat {
  const uid = asText(message.uid || message.id);
  const userType = asNumber(message.usertype, 30);
  const name = asText(message.uname || message.user_nickname || message.user_nicename || t("me.defaultUser"));
  const messageID = asText(message.message_id);
  const eventID = asText(message.event_id);
  return {
    id: messageID || eventID || `${type}-${uid || "system"}-${Date.now()}-${Math.random().toString(16).slice(2)}`,
    messageID: messageID || undefined,
    eventID: eventID || undefined,
    sequence: asNumber(message.sequence, 0) || undefined,
    createdAt: asNumber(message.created_at, 0) || undefined,
    uid,
    name: type === "system" ? t("live.system") : name,
    content: content ?? ctText(message),
    type,
    badge: type === "system" ? t("live.system") : userType === 40 ? t("live.admin") : asNumber(message.isAnchor, 0) === 1 ? t("home.host") : undefined,
    level: asNumber(message.level, 0),
    vipType: asNumber(message.vip_type, 0),
    guardType: asNumber(message.guard_type, 0),
    liangName: asText(message.liangname),
    anchor: asNumber(message.isAnchor, 0) === 1 || userType === 50,
    manager: userType === 40
  };
}

function createEnterUser(ct: Record<string, unknown>) {
  return {
    id: asText(ct.id),
    uid: asText(ct.id),
    user_nicename: asText(ct.user_nickname || ct.user_nicename || t("me.defaultUser")),
    user_nickname: asText(ct.user_nickname || ct.user_nicename || t("me.defaultUser")),
    avatar: asText(ct.avatar),
    avatar_thumb: asText(ct.avatar_thumb || ct.avatar),
    level: asText(ct.level),
    vip: { type: asText(ct.vip_type || "0") },
    liang: { name: asText(ct.liangname || "0") },
    guard_type: asText(ct.guard_type || "0"),
    usertype: asText(ct.usertype || "30")
  } as UserProfile;
}

export class LiveSocketClient {
  private connected = false;
  private options: LiveSocketOptions;
  private groupID = "";
  private stopMessages?: () => void;
  private stopConnection?: () => void;
  private seenMessageIDs = new Set<string>();
  private leaveTask?: Promise<void>;
  private stopped = true;
  private presenceSent = false;

  constructor(options: LiveSocketOptions) {
    this.options = options;
  }

  async connect() {
    this.disconnect();
    this.stopped = false;
    this.stopConnection = onNativeLiveConnection((snapshot) => {
      if (this.stopped) {
        return;
      }
      this.bindConversation(snapshot.conversationID);
      this.connected = snapshot.state === "ready";
      this.options.onConnect?.(this.connected, snapshot.state);
      if (this.connected && !this.presenceSent) {
        this.presenceSent = true;
        void this.emitConn().catch(() => {
          this.presenceSent = false;
        });
      }
    });
    try {
      const conversationID = await connectNativeLive(this.options.liveUid, this.options.stream);
      if (!this.stopped) {
        this.bindConversation(conversationID);
      }
    } catch (error: any) {
      if (this.stopped) {
        return;
      }
      this.connected = false;
      this.options.onError?.(error?.message || t("core.liveGroupConnectFailed"));
    }
  }

  disconnect() {
    this.stopped = true;
    this.stopMessages?.();
    this.stopConnection?.();
    disconnectNativeLive();
    this.stopMessages = undefined;
    this.stopConnection = undefined;
    this.groupID = "";
    this.connected = false;
    this.presenceSent = false;
    this.seenMessageIDs.clear();
    this.options.onConnect?.(false, "idle");
  }

  isConnected() {
    return this.connected;
  }

  leave() {
    if (this.leaveTask) {
      return this.leaveTask;
    }
    if (!this.connected) {
      this.disconnect();
      return Promise.resolve();
    }
    const session = getSession();
    const payload = createPayload({
      _method_: "disconnect" satisfies SocketMethod,
      action: "0",
      msgtype: "0",
      uid: session.uid,
      ct: { id: session.uid }
    });
    this.leaveTask = this.emitBroadcast(payload)
      .catch(() => undefined)
      .then(() => {
        this.disconnect();
        this.leaveTask = undefined;
      });
    return this.leaveTask;
  }

  sendChat(content: string): Promise<void> {
    const user = getSession().user;
    const message: Record<string, unknown> = {
      _method_: "SendMsg" satisfies SocketMethod,
      action: "0",
      msgtype: "2",
      usertype: String(this.options.userType || 30),
      isAnchor: this.options.isAnchor ? "1" : "0",
      level: asText(user?.level || "0"),
      uname: userNiceName(user),
      uid: getSession().uid,
      liangname: userLiangName(user),
      vip_type: String(userVipType(user)),
      guard_type: String(this.options.guardType || 0),
      ct: content
    };
    return this.emitBroadcast(createPayload(message));
  }

  sendKick(toUid: string, toName: string) {
    const user = getSession().user;
    void this.emitBroadcast(createPayload({
      _method_: "KickUser" satisfies SocketMethod,
      action: "2",
      msgtype: "4",
      level: asText(user?.level || "0"),
      uname: userNiceName(user),
      uid: getSession().uid,
      touid: toUid,
      toname: toName,
      ct: t("core.userRemovedRoom", { user: toName }),
      ct_en: `${toName} was kicked out of the room`
    })).catch(() => undefined);
  }

  sendShutUp(toUid: string, toName: string, type = 1) {
    const user = getSession().user;
    void this.emitBroadcast(createPayload({
      _method_: "ShutUpUser" satisfies SocketMethod,
      action: "1",
      msgtype: "4",
      level: asText(user?.level || "0"),
      uname: userNiceName(user),
      uid: getSession().uid,
      touid: toUid,
      toname: toName,
      ct: type === 0 ? t("core.userMutedForever", { user: toName }) : t("core.userMutedSession", { user: toName }),
      ct_en: `${toName}${type === 0 ? " is permanently banned" : " has been banned from this site"}`
    })).catch(() => undefined);
  }

  sendSetAdmin(action: number, toUid: string, toName: string) {
    const user = getSession().user;
    void this.emitBroadcast(createPayload({
      _method_: "setAdmin" satisfies SocketMethod,
      action: String(action),
      msgtype: "1",
      uname: userNiceName(user),
      uid: getSession().uid,
      touid: toUid,
      toname: toName,
      ct: action === 1 ? t("core.userMadeAdmin", { user: toName }) : t("core.userRemovedAdmin", { user: toName }),
      ct_en: `${toName}${action === 1 ? " is set as administrator" : " was removed as administrator"}`
    })).catch(() => undefined);
  }

  private emitConn(): Promise<void> {
    const session = getSession();
    const user = session.user;
    return this.emitBroadcast(createPayload({
      _method_: "SendMsg" satisfies SocketMethod,
      action: "0",
      msgtype: "0",
      uid: session.uid,
      ct: {
        id: session.uid,
        user_nickname: userNiceName(user),
        avatar: userAvatar(user),
        avatar_thumb: userAvatar(user),
        level: asText(user?.level || "0"),
        vip_type: String(userVipType(user)),
        liangname: userLiangName(user),
        guard_type: String(this.options.guardType || 0),
        usertype: String(this.options.userType || 30)
      }
    }));
  }

  private async emitBroadcast(payload: Record<string, unknown>): Promise<void> {
    if (!this.groupID || !this.connected) {
      const error = new Error(t("live.chatServerDisconnected"));
      this.options.onError?.(error.message);
      throw error;
    }
    try {
      await sendNativeLiveMessage(payload);
    } catch (error: any) {
      const normalized = error instanceof Error
        ? error
        : new Error(error?.message || t("core.liveMessageFailed"));
      this.options.onError?.(normalized.message);
      throw normalized;
    }
  }

  private bindConversation(conversationID: string) {
    const nextGroupID = String(conversationID || "");
    if (nextGroupID === this.groupID) {
      return;
    }
    if (this.groupID) {
      this.seenMessageIDs.clear();
      this.presenceSent = false;
    }
    this.stopMessages?.();
    this.stopMessages = undefined;
    this.groupID = nextGroupID;
    if (nextGroupID) {
      this.stopMessages = onNativeLiveMessage(nextGroupID, (payload) => {
        this.handleBroadcasting(payload);
      });
    }
  }

  private sendRequestFans() {
    // 在线成员由 OpenIM 群组成员列表维护，不再注入虚假观众。
  }

  private handleBroadcasting(payload: unknown) {
    const list = Array.isArray(payload) ? payload : [payload];
    list.forEach((item) => {
      if (item === "stopplay") {
        this.options.onLiveEnd?.(t("core.liveRoomClosed"));
        return;
      }
      this.handlePayload(item);
    });
  }

  private handlePayload(payload: unknown) {
    const root = parseRecord(payload);
    const identities = [asText(root.event_id), asText(root.message_id)]
      .map((value) => value.trim())
      .filter(Boolean);
    if (identities.some((identity) => this.seenMessageIDs.has(identity))) {
      return;
    }
    identities.forEach((identity) => this.seenMessageIDs.add(identity));
    while (this.seenMessageIDs.size > 600) {
      const oldest = this.seenMessageIDs.values().next().value;
      if (!oldest) {
        break;
      }
      this.seenMessageIDs.delete(oldest);
    }
    const sourceMessage = firstMessage(root);
    if (!sourceMessage) {
      return;
    }
    const message: Record<string, unknown> = {
      ...sourceMessage,
      message_id: root.message_id,
      event_id: root.event_id,
      sequence: root.sequence,
      from_history: root.from_history === true,
      created_at: root.created_at
    };
    const method = asText(message._method_) as SocketMethod;
    if (method === "SystemNot" || method === "warning") {
      this.options.onChat?.(createChatMessage(message, "system"));
      return;
    }
    if (method === "KickUser") {
      const content = ctText(message);
      this.options.onChat?.(createChatMessage(message, "system", content));
      this.options.onKick?.(asText(message.touid));
      return;
    }
    if (method === "ShutUpUser") {
      const content = ctText(message);
      this.options.onChat?.(createChatMessage(message, "system", content));
      this.options.onShutUp?.(asText(message.touid), content);
      return;
    }
    if (method === "setAdmin") {
      const content = ctText(message);
      this.options.onChat?.(createChatMessage(message, "system", content));
      this.options.onSetAdmin?.(asText(message.touid), asNumber(message.action, 0));
      return;
    }
    if (method === "StartEndLive") {
      this.options.onLiveEnd?.(ctText(message) || t("live.liveEnded"));
      return;
    }
    if (method === "disconnect") {
      const ct = parseRecord(message.ct);
      this.options.onLeave?.(asText(ct.id || message.uid));
      return;
    }
    if (method === "requestFans") {
      this.handleFakeFans(message);
      return;
    }
    if (method === "BuyGuard") {
      this.options.onChat?.(createChatMessage(message, "system", t("core.guardActivated", { user: asText(message.uname) })));
      this.options.onVotes?.(asText(message.votestotal));
      return;
    }
    if (method === "SendRed") {
      this.options.onChat?.(createChatMessage(message, "redpack", `${asText(message.uname || t("home.host"))}${ctText(message)}`));
      return;
    }
    if (method === "SendMsg") {
      this.handleSendMsg(root, message);
      return;
    }
    if (method === "SendGift") {
      this.handleSendGift(message);
    }
  }

  private handleSendMsg(root: Record<string, unknown>, message: Record<string, unknown>) {
    const retcode = asText(root.retcode);
    if (retcode === "409002") {
      this.options.onError?.(t("live.youWereMuted"));
      return;
    }
    const msgtype = asText(message.msgtype);
    if (msgtype === "0") {
      const ct = parseRecord(message.ct);
      const user = createEnterUser(ct);
      const chat = createChatMessage({
        ...ct,
        uid: ct.id,
        uname: ct.user_nickname,
        isAnchor: "0"
      }, "enter", t("core.enteredLiveRoom"));
      this.options.onEnter?.({ user, chat });
      return;
    }
    if (msgtype === "2") {
      const heart = asNumber(message.heart, 0);
      this.options.onChat?.(createChatMessage(message, heart > 0 ? "light" : "normal"));
    }
  }

  private handleSendGift(message: Record<string, unknown>) {
    const gift = parseRecord(message.ct);
    const giftCount = asNumber(gift.giftcount, 1);
    const giftName = asText(gift.giftname || t("live.gift"));
    const name = asText(message.uname || t("me.defaultUser"));
    const chat = createChatMessage(message, "gift", t("core.sentGifts", { count: giftCount, gift: giftName }));
    const event: LiveSocketGift = {
      uid: asText(message.uid),
      name,
      avatar: displayUrl(asText(message.uhead), "/static/brand/icon-round.webp"),
      giftName,
      effectURL: displayUrl(asText(gift.giftsvga)),
      orderID: asText(gift.orderid),
      fromHistory: message.from_history === true,
      giftIcon: displayUrl(asText(gift.gifticon), "/static/brand/icon-round.webp"),
      giftCount,
      votes: asText(gift.votestotal || gift.votes),
      raw: gift,
      chat
    };
    this.options.onGift?.(event);
  }

  private handleFakeFans(message: Record<string, unknown>) {
    const ct = parseRecord(message.ct);
    const data = parseRecord(ct.data);
    const info = Array.isArray(data.info) ? data.info : [];
    const first = parseRecord(info[0]);
    const listRaw = first.list;
    let list: unknown[] = [];
    if (typeof listRaw === "string") {
      try {
        list = JSON.parse(listRaw);
      } catch {
        list = [];
      }
    } else if (Array.isArray(listRaw)) {
      list = listRaw;
    }
    if (list.length) {
      this.options.onFakeFans?.(list as UserProfile[]);
    }
  }
}
