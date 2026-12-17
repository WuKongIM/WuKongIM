export const SUPPORTED_LOCALES = [
  'en',
  'zh-CN',
  'zh-TW',
  'ja',
  'ko',
  'es',
  'pt-BR',
  'ru',
] as const

export type Locale = (typeof SUPPORTED_LOCALES)[number]

export const LOCALE_LABELS: Record<Locale, string> = {
  en: 'English',
  'zh-CN': '简体中文',
  'zh-TW': '繁體中文',
  ja: '日本語',
  ko: '한국어',
  es: 'Español',
  'pt-BR': 'Português',
  ru: 'Русский',
}

export const LOCALE_STORAGE_KEY = 'wk-demo-lang'

export type BrowserLanguages = { languages?: readonly string[], language?: string }
export type LocaleChangeListener = (locale: Locale) => void

const VALID_TAG_RE = /^[a-z]{2,3}(?:-[a-z0-9]{2,8})*$/

export function normalizeLocale(raw?: string | null): Locale | null {
  if (typeof raw !== 'string') return null
  const cleaned = raw.trim().toLowerCase().replace(/_/g, '-')
  if (!cleaned || !VALID_TAG_RE.test(cleaned)) return null
  const parts = cleaned.split('-')
  const primary = parts[0]
  if (primary === 'en') return 'en'
  if (primary === 'zh') {
    if (parts.includes('hans')) return 'zh-CN'
    if (
      parts.includes('hant') ||
      parts.includes('tw') ||
      parts.includes('hk') ||
      parts.includes('mo')
    ) {
      return 'zh-TW'
    }
    return 'zh-CN'
  }
  if (primary === 'ja') return 'ja'
  if (primary === 'ko') return 'ko'
  if (primary === 'es') return 'es'
  if (primary === 'pt') return 'pt-BR'
  if (primary === 'ru') return 'ru'
  return null
}

// Priority: URL languageOverride > storedLang > browser > 'en' fallback.
export function detectLocale(
  browser?: BrowserLanguages,
  languageOverride?: string | null,
  storedLang?: string | null,
): Locale {
  const fromOverride = normalizeLocale(languageOverride)
  if (fromOverride) return fromOverride

  const fromStorage = normalizeLocale(storedLang)
  if (fromStorage) return fromStorage

  const languages = [...(browser?.languages ?? []), browser?.language ?? '']
  for (const language of languages) {
    const matched = normalizeLocale(language)
    if (matched) return matched
  }
  return 'en'
}

function safeReadStorage(key: string): string | null {
  try {
    if (typeof window === 'undefined' || !window.localStorage) return null
    return window.localStorage.getItem(key)
  } catch {
    return null
  }
}

function safeWriteStorage(key: string, value: string): void {
  try {
    if (typeof window === 'undefined' || !window.localStorage) return
    window.localStorage.setItem(key, value)
  } catch {
    // Ignore private browsing or storage quota errors.
  }
}

let activeLocale: Locale = 'en'
let initialized = false
let homeLinkHookInstalled = false
let localeTracker: (() => void) | null = null
const listeners = new Set<LocaleChangeListener>()

function applyDocumentLang(next: Locale): void {
  if (typeof document !== 'undefined' && document.documentElement) {
    document.documentElement.lang = next
  }
}

function installCrossOriginHomeHook(): void {
  if (homeLinkHookInstalled || typeof document === 'undefined' || typeof window === 'undefined') {
    return
  }
  homeLinkHookInstalled = true
  document.addEventListener('click', (event) => {
    if (
      event.defaultPrevented ||
      event.button !== 0 ||
      event.metaKey ||
      event.ctrlKey ||
      event.shiftKey ||
      event.altKey
    ) {
      return
    }
    const target = event.target as HTMLElement | null
    const link = target?.closest?.('a[data-demo-home]') as HTMLAnchorElement | null
    if (!link || !link.href) return
    try {
      const dest = new URL(link.href, window.location.origin)
      // Same-origin pages share localStorage directly; only cross-port loopback links need ?lang=.
      if (dest.origin === window.location.origin) return
      if (!['127.0.0.1', 'localhost', '[::1]'].includes(dest.hostname)) return
      dest.searchParams.set('lang', activeLocale)
      event.preventDefault()
      window.location.href = dest.href
    } catch {
      // Fall back to default link navigation.
    }
  })
}

export function setLocaleTracker(tracker: (() => void) | null): void {
  localeTracker = tracker
}

export function initLocale(): Locale {
  if (typeof window === 'undefined') {
    activeLocale = 'en'
    initialized = true
    return activeLocale
  }
  const urlLang = new URLSearchParams(window.location.search).get('lang')
  const explicitUrl = normalizeLocale(urlLang)
  const storedLang = safeReadStorage(LOCALE_STORAGE_KEY)
  activeLocale = detectLocale(
    typeof navigator === 'undefined' ? undefined : navigator,
    urlLang,
    storedLang,
  )
  if (explicitUrl) {
    safeWriteStorage(LOCALE_STORAGE_KEY, explicitUrl)
  }
  initialized = true
  applyDocumentLang(activeLocale)
  installCrossOriginHomeHook()
  return activeLocale
}

export function getLocale(): Locale {
  localeTracker?.()
  if (!initialized) return initLocale()
  return activeLocale
}

export function setLocale(next: Locale): Locale {
  const normalized = normalizeLocale(next) ?? 'en'
  const changed = !initialized || activeLocale !== normalized
  activeLocale = normalized
  initialized = true
  safeWriteStorage(LOCALE_STORAGE_KEY, normalized)
  applyDocumentLang(normalized)
  if (typeof window !== 'undefined' && typeof history !== 'undefined') {
    try {
      const url = new URL(window.location.href)
      url.searchParams.set('lang', normalized)
      history.replaceState(history.state, '', url.pathname + url.search + url.hash)
    } catch {
      // Ignore history restrictions in non-standard contexts.
    }
  }
  if (changed) {
    listeners.forEach((listener) => {
      try {
        listener(normalized)
      } catch {
        // Keep other listeners running.
      }
    })
  }
  return normalized
}

export function onLocaleChange(listener: LocaleChangeListener): () => void {
  listeners.add(listener)
  return () => {
    listeners.delete(listener)
  }
}

const en = {
  language: 'Language',
  chatDemo: 'Chat demo',
  demoTools: 'Demo tools',
  backToChats: 'Back to chats',
  backToHome: 'Back to home',
  currentAccount: 'Current account',
  online: 'Connected',
  offline: 'Disconnected',
  connecting: 'Connecting',
  authRejected: 'Auth failed',
  connectionFailed: 'Could not connect. Check the API URL and synchronize again.',
  loginTitle: 'Welcome to your chat',
  loginIntro: 'Connect to WuKongIM with your account.',
  loggingIn: 'Logging in…',
  welcomeChat: 'Your conversations, in one place',
  selectChatHint: 'Choose a conversation or start a new chat.',
  emptyChats: 'No conversations yet',
  emptyChatsHint: 'Use + to start your first chat.',
  chatsSyncFailed: 'Could not load chats.',
  firstMessageHint: 'Say hello to start the conversation.',
  loadingMessages: 'Loading…',
  historyStart: 'Beginning of conversation',
  newMessages: '{count} new messages',
  jumpLatest: 'Latest messages',
  sendFailed: 'Send failed',
  sendFailedDraft: 'Could not send. Your draft is kept.',
  keyboardHint: 'Enter to send · Shift + Enter for a new line',
  recipientLabel: 'Recipient UID',
  groupLabel: 'Group ID',
  openChatFailed: 'Could not open this chat. Check the ID and try again.',
  openingChat: 'Opening…',

  edit: 'Edit',
  edited: 'Edited',
  editingMessage: 'Editing message',
  saveEdit: 'Save changes',
  cancelEdit: 'Cancel',
  savingEdit: 'Saving…',
  retryEdit: 'Retry',
  reloadEdit: 'Reload',
  discardEdit: 'Discard your unsaved changes? Choose Cancel to continue editing.',
  editConflict: 'This message changed on another device. The latest message is shown above; your draft is kept. Review it before saving again.',
  editFailed: 'Could not save. Your draft is kept. Please try again.',
  editNotFound: 'This message is no longer available. Your draft is kept.',
  editOutcomeUnknown: 'The result is not confirmed. Retry this same draft before changing it or leaving editing.',
  editReloadFailed: 'Could not load the latest message. Reload it before saving again; your draft is kept.',
  messageSyncFailed: 'Could not synchronize messages. Reopen the chat or synchronize again.',
  staleMessage: 'Message needs to be reloaded',

  threadTitle: 'Thread',
  replyInThread: 'Reply',
  threadSingleReply: '1 reply',
  threadReplyCount: '{count} replies',
  closeThread: 'Close thread',
  threadEmptyHint: 'No replies yet. Start the thread below.',
  threadReplyPlaceholder: 'Reply in thread',
  sendReply: 'Send reply',
  loadEarlierReplies: 'Load earlier replies',
  threadStart: 'Beginning of thread',
  threadSyncFailed: 'Could not load thread replies. Please try again.',

  appTitle: 'WuKongIM Demo',
  sdkVersion: 'WuKongIM Demo, SDK version: [v{version}]',
  logo: 'WuKongIM logo',
  apiAddress: 'API base URL',
  apiAddressPlaceholder: 'Enter the API base URL',
  username: 'Account',
  usernamePlaceholder: 'Enter a test account UID',
  password: 'Token',
  passwordPlaceholder: 'Enter a test account Web token',
  login: 'Log in',
  existingTokenHint: 'Test credentials are created or updated by default. Uncheck the option to use an existing Web token. Credentials stay in this tab.',
  createDemoCredentials: 'Create or update demo credentials (test accounts only)',
  loginFailed: 'Check the API URL, UID and token, and allow session storage. Demo registration may also be refused by the server.',
  authenticationFailed: 'Authentication failed: check the existing Web token',
  resync: 'Synchronize again',
  loadEarlier: 'Load earlier messages',
  finishDraftBeforeSync: 'Send or save the current draft before synchronizing again.',
  logout: 'Log out',
  chatList: 'Chats',
  notConnected: '{uid} (Not connected)',
  connected: '{uid} (Connected)',
  connectedNode: '{uid} (Connected - Node: {node})',
  disconnected: '{uid} (Disconnected)',
  starProject: 'Give us a star on GitHub',
  chooseChat: 'Start a chat',
  groupChatTitle: 'Group: {id}',
  directChatTitle: 'Direct chat: {id}',
  directChat: 'Direct chat',
  groupChat: 'Group chat',
  recipientPlaceholder: 'Enter the recipient account',
  groupPlaceholder: 'Enter the group ID',
  messagePlaceholder: 'Enter a message',
  sending: 'Sending',
  customMessage: 'Custom message',
  send: 'Send',
  confirm: 'OK',
  orderNumber: 'Order: {number}',
  orderQuantity: 'Quantity: {count}',
  sampleProduct: 'Cocoa lemon milk tea',
  orderDigest: '[Order message]',
  messageDigest: '[Message]',
  unknownMessageDigest: '[Unknown message]',
  imageDigest: '[Image]',
  requestNotFound: 'Request URL not found (404)',
  unknownError: 'Unknown error',
  justNow: 'Just now',
  yesterday: 'Yesterday',
  dayBeforeYesterday: '2 days ago',
}

export type MessageKey = keyof typeof en

const zhCN: Record<MessageKey, string> = {
  language: '切换语言',
  chatDemo: '聊天演示',
  demoTools: '演示工具',
  backToChats: '返回聊天列表',
  backToHome: '返回首页',
  currentAccount: '当前账号',
  online: '已连接',
  offline: '未连接',
  connecting: '连接中',
  authRejected: '认证失败',
  connectionFailed: '连接失败，请检查 API 地址后重新同步。',
  loginTitle: '开始聊天',
  loginIntro: '使用你的账号连接 WuKongIM。',
  loggingIn: '登录中…',
  welcomeChat: '从一条消息开始',
  selectChatHint: '选择左侧会话，或开启新的聊天。',
  emptyChats: '还没有会话',
  emptyChatsHint: '点击右上角 + 开始聊天。',
  chatsSyncFailed: '会话列表加载失败。',
  firstMessageHint: '发一条消息，开启会话。',
  loadingMessages: '加载中…',
  historyStart: '会话开始',
  newMessages: '{count} 条新消息',
  jumpLatest: '回到最新消息',
  sendFailed: '发送失败',
  sendFailedDraft: '发送失败，草稿已保留。',
  keyboardHint: 'Enter 发送 · Shift + Enter 换行',
  recipientLabel: '对方 UID',
  groupLabel: '群组 ID',
  openChatFailed: '无法打开会话，请检查 ID 后重试。',
  openingChat: '打开中…',

  edit: '编辑',
  edited: '已编辑',
  editingMessage: '正在编辑消息',
  saveEdit: '保存修改',
  cancelEdit: '取消',
  savingEdit: '保存中…',
  retryEdit: '重试',
  reloadEdit: '重新读取',
  discardEdit: '放弃尚未保存的修改？选择“取消”可继续编辑。',
  editConflict: '消息已在另一台设备修改，上方已展示最新正文，当前草稿已保留。请检查后再次保存。',
  editFailed: '保存失败，编辑草稿已保留，请重试。',
  editNotFound: '这条消息已不存在，编辑草稿已保留。',
  editOutcomeUnknown: '尚未确认保存结果。请先重试同一份修改，再修改草稿或离开编辑。',
  editReloadFailed: '读取最新消息失败。请先重新读取，再保存修改；草稿已保留。',
  messageSyncFailed: '消息同步失败，请重新打开会话或重新同步。',
  staleMessage: '消息需重新加载',

  threadTitle: '讨论串',
  replyInThread: '回复',
  threadSingleReply: '1 条回复',
  threadReplyCount: '{count} 条回复',
  closeThread: '关闭讨论串',
  threadEmptyHint: '还没有回复，在下方开始讨论。',
  threadReplyPlaceholder: '回复讨论串',
  sendReply: '发送回复',
  loadEarlierReplies: '加载更早回复',
  threadStart: '讨论串开始',
  threadSyncFailed: '加载讨论串回复失败，请重试。',

  appTitle: '悟空IM演示程序',
  sdkVersion: '悟空IM演示程序，当前SDK版本：[v{version}]',
  logo: '悟空IM标志',
  apiAddress: 'API基地址',
  apiAddressPlaceholder: '请输入API基地址',
  username: '登录账号',
  usernamePlaceholder: '请输入测试账号 UID',
  password: '登录 Token',
  passwordPlaceholder: '请输入测试账号 Web Token',
  login: '登录',
  existingTokenHint: '默认创建或更新测试账号凭据；使用已有 Web Token 时请取消勾选。凭据仅保存在当前标签页。',
  createDemoCredentials: '创建或更新演示凭据（仅测试账号）',
  loginFailed: '请检查 API 地址、UID、Token 及浏览器会话存储权限；创建演示凭据时还需确认服务端允许该操作。',
  authenticationFailed: '凭据校验失败，请检查原有 Web Token',
  resync: '重新同步',
  loadEarlier: '加载更早消息',
  finishDraftBeforeSync: '请先发送或保存当前草稿，再重新同步。',
  logout: '退出',
  chatList: '聊天列表',
  notConnected: '{uid}(未连接)',
  connected: '{uid}(连接成功)',
  connectedNode: '{uid}(连接成功-节点:{node})',
  disconnected: '{uid}(断开)',
  starProject: '在 GitHub 上支持我们',
  chooseChat: '开始聊天',
  groupChatTitle: '群{id}',
  directChatTitle: '单聊{id}',
  directChat: '单聊',
  groupChat: '群聊',
  recipientPlaceholder: '请输入对方登录名',
  groupPlaceholder: '请输入群组ID',
  messagePlaceholder: '请输入消息',
  sending: '发送中',
  customMessage: '自定义消息',
  send: '发送',
  confirm: '确定',
  orderNumber: '订单号：{number}',
  orderQuantity: '共{count}件',
  sampleProduct: '可可柠檬鲜美奶茶',
  orderDigest: '[订单消息]',
  messageDigest: '[消息]',
  unknownMessageDigest: '[未知消息]',
  imageDigest: '[图片]',
  requestNotFound: '请求地址没有找到（404）',
  unknownError: '未知错误',
  justNow: '刚刚',
  yesterday: '昨天',
  dayBeforeYesterday: '前天',
}

const zhTW: Record<MessageKey, string> = {
  language: '切換語言',
  chatDemo: '聊天示範',
  demoTools: '示範工具',
  backToChats: '返回聊天清單',
  backToHome: '返回首頁',
  currentAccount: '目前帳號',
  online: '已連線',
  offline: '未連線',
  connecting: '連線中',
  authRejected: '驗證失敗',
  connectionFailed: '連線失敗，請檢查 API 位址後重新同步。',
  loginTitle: '開始聊天',
  loginIntro: '使用你的帳號連線至 WuKongIM。',
  loggingIn: '登入中…',
  welcomeChat: '從一則訊息開始',
  selectChatHint: '選擇左側對話，或開啟新的聊天。',
  emptyChats: '尚無對話',
  emptyChatsHint: '點選右上角 + 開始聊天。',
  chatsSyncFailed: '對話清單載入失敗。',
  firstMessageHint: '傳送一則訊息，開始對話。',
  loadingMessages: '載入中…',
  historyStart: '對話起點',
  newMessages: '{count} 則新訊息',
  jumpLatest: '跳至最新訊息',
  sendFailed: '傳送失敗',
  sendFailedDraft: '傳送失敗，草稿已保留。',
  keyboardHint: 'Enter 傳送 · Shift + Enter 換行',
  recipientLabel: '對方 UID',
  groupLabel: '群組 ID',
  openChatFailed: '無法開啟對話，請檢查 ID 後再試。',
  openingChat: '開啟中…',

  edit: '編輯',
  edited: '已編輯',
  editingMessage: '正在編輯訊息',
  saveEdit: '儲存變更',
  cancelEdit: '取消',
  savingEdit: '儲存中…',
  retryEdit: '重試',
  reloadEdit: '重新載入',
  discardEdit: '要捨棄尚未儲存的變更嗎？選擇「取消」可繼續編輯。',
  editConflict: '此訊息已在其他裝置上變更。上方已顯示最新內容，你的草稿已保留。請確認後再次儲存。',
  editFailed: '儲存失敗，編輯草稿已保留，請重試。',
  editNotFound: '這則訊息已不存在，編輯草稿已保留。',
  editOutcomeUnknown: '尚未確認儲存結果。請先重試同一份草稿，再修改內容或離開編輯。',
  editReloadFailed: '載入最新訊息失敗。請先重新載入，再儲存變更；草稿已保留。',
  messageSyncFailed: '訊息同步失敗，請重新開啟對話或重新同步。',
  staleMessage: '訊息需重新載入',

  threadTitle: '討論串',
  replyInThread: '回覆',
  threadSingleReply: '1 則回覆',
  threadReplyCount: '{count} 則回覆',
  closeThread: '關閉討論串',
  threadEmptyHint: '尚無回覆，在下方開始討論。',
  threadReplyPlaceholder: '在討論串中回覆',
  sendReply: '傳送回覆',
  loadEarlierReplies: '載入較早回覆',
  threadStart: '討論串起點',
  threadSyncFailed: '載入討論串回覆失敗，請重試。',

  appTitle: 'WuKongIM 示範程式',
  sdkVersion: 'WuKongIM 示範程式，目前 SDK 版本：[v{version}]',
  logo: 'WuKongIM 標誌',
  apiAddress: 'API 基礎位址',
  apiAddressPlaceholder: '請輸入 API 基礎位址',
  username: '登入帳號',
  usernamePlaceholder: '請輸入測試帳號 UID',
  password: '登入 Token',
  passwordPlaceholder: '請輸入測試帳號 Web Token',
  login: '登入',
  existingTokenHint: '預設會建立或更新測試帳號憑證；若要使用既有 Web Token 請取消勾選。憑證僅儲存於目前分頁。',
  createDemoCredentials: '建立或更新示範憑證（僅測試帳號）',
  loginFailed: '請檢查 API 位址、UID、Token 及瀏覽器工作階段儲存權限；建立示範憑證時也需確認伺服器允許此操作。',
  authenticationFailed: '憑證驗證失敗，請檢查既有的 Web Token',
  resync: '重新同步',
  loadEarlier: '載入較早訊息',
  finishDraftBeforeSync: '請先傳送或儲存目前草稿，再重新同步。',
  logout: '登出',
  chatList: '聊天清單',
  notConnected: '{uid}（未連線）',
  connected: '{uid}（已連線）',
  connectedNode: '{uid}（已連線 - 節點：{node}）',
  disconnected: '{uid}（已斷線）',
  starProject: '在 GitHub 上給我們一顆星',
  chooseChat: '開始聊天',
  groupChatTitle: '群組：{id}',
  directChatTitle: '單聊：{id}',
  directChat: '單聊',
  groupChat: '群聊',
  recipientPlaceholder: '請輸入對方帳號',
  groupPlaceholder: '請輸入群組 ID',
  messagePlaceholder: '請輸入訊息',
  sending: '傳送中',
  customMessage: '自訂訊息',
  send: '傳送',
  confirm: '確定',
  orderNumber: '訂單編號：{number}',
  orderQuantity: '共 {count} 件',
  sampleProduct: '可可檸檬鮮奶茶',
  orderDigest: '[訂單訊息]',
  messageDigest: '[訊息]',
  unknownMessageDigest: '[未知訊息]',
  imageDigest: '[圖片]',
  requestNotFound: '找不到請求的網址（404）',
  unknownError: '未知錯誤',
  justNow: '剛剛',
  yesterday: '昨天',
  dayBeforeYesterday: '前天',
}

const ja: Record<MessageKey, string> = {
  language: '言語を切り替え',
  chatDemo: 'チャットデモ',
  demoTools: 'デモツール',
  backToChats: 'チャット一覧へ',
  backToHome: 'ホームへ',
  currentAccount: '現在のアカウント',
  online: '接続済み',
  offline: '未接続',
  connecting: '接続中',
  authRejected: '認証失敗',
  connectionFailed: '接続できませんでした。API URL を確認して再同期してください。',
  loginTitle: 'チャットを始める',
  loginIntro: 'アカウントで WuKongIM に接続します。',
  loggingIn: 'ログイン中…',
  welcomeChat: 'すべての会話をひとつに',
  selectChatHint: '会話を選択するか、新しいチャットを始めましょう。',
  emptyChats: 'まだ会話がありません',
  emptyChatsHint: '右上の + からチャットを開始してください。',
  chatsSyncFailed: 'チャット一覧を読み込めませんでした。',
  firstMessageHint: 'メッセージを送って会話を始めましょう。',
  loadingMessages: '読み込み中…',
  historyStart: '会話の先頭',
  newMessages: '{count} 件の新着メッセージ',
  jumpLatest: '最新メッセージへ',
  sendFailed: '送信失敗',
  sendFailedDraft: '送信できませんでした。下書きは保持されています。',
  keyboardHint: 'Enter で送信 · Shift + Enter で改行',
  recipientLabel: '送信先 UID',
  groupLabel: 'グループ ID',
  openChatFailed: 'チャットを開けませんでした。ID を確認して再試行してください。',
  openingChat: '開いています…',

  edit: '編集',
  edited: '編集済み',
  editingMessage: 'メッセージを編集中',
  saveEdit: '変更を保存',
  cancelEdit: 'キャンセル',
  savingEdit: '保存中…',
  retryEdit: '再試行',
  reloadEdit: '再読み込み',
  discardEdit: '未保存の変更を破棄しますか？編集を続けるには「キャンセル」を選んでください。',
  editConflict: 'このメッセージは別の端末で更新されました。上に最新の内容を表示し、下書きは保持しています。確認してから再度保存してください。',
  editFailed: '保存できませんでした。下書きは保持されています。再試行してください。',
  editNotFound: 'このメッセージは存在しません。下書きは保持されています。',
  editOutcomeUnknown: '保存結果を確認できませんでした。内容を変更したり編集を終えたりする前に、この下書きで再試行してください。',
  editReloadFailed: '最新メッセージを読み込めませんでした。再読み込みしてから保存してください（下書きは保持されています）。',
  messageSyncFailed: 'メッセージの同期に失敗しました。チャットを開き直すか再同期してください。',
  staleMessage: 'メッセージの再読み込みが必要です',

  threadTitle: 'スレッド',
  replyInThread: '返信',
  threadSingleReply: '1 件の返信',
  threadReplyCount: '{count} 件の返信',
  closeThread: 'スレッドを閉じる',
  threadEmptyHint: 'まだ返信がありません。下からスレッドを始めましょう。',
  threadReplyPlaceholder: 'スレッドに返信',
  sendReply: '返信を送信',
  loadEarlierReplies: '以前の返信を読み込む',
  threadStart: 'スレッドの先頭',
  threadSyncFailed: 'スレッドの返信を読み込めませんでした。再試行してください。',

  appTitle: 'WuKongIM デモ',
  sdkVersion: 'WuKongIM デモ、SDK バージョン: [v{version}]',
  logo: 'WuKongIM ロゴ',
  apiAddress: 'API ベース URL',
  apiAddressPlaceholder: 'API ベース URL を入力',
  username: 'アカウント',
  usernamePlaceholder: 'テストアカウント UID を入力',
  password: 'トークン',
  passwordPlaceholder: 'テストアカウントの Web トークンを入力',
  login: 'ログイン',
  existingTokenHint: '既定ではテスト用認証情報を作成または更新します。既存の Web トークンを使う場合はチェックを外してください。認証情報はこのタブ内のみに保存されます。',
  createDemoCredentials: 'デモ用認証情報を作成または更新（テストアカウント専用）',
  loginFailed: 'API URL・UID・トークンとブラウザのセッションストレージ設定を確認してください。デモ登録がサーバー側で拒否された可能性もあります。',
  authenticationFailed: '認証に失敗しました。既存の Web トークンを確認してください',
  resync: '再同期',
  loadEarlier: '以前のメッセージを読み込む',
  finishDraftBeforeSync: '再同期する前に、現在の下書きを送信または保存してください。',
  logout: 'ログアウト',
  chatList: 'チャット',
  notConnected: '{uid}（未接続）',
  connected: '{uid}（接続済み）',
  connectedNode: '{uid}（接続済み - ノード: {node}）',
  disconnected: '{uid}（切断）',
  starProject: 'GitHub でスターを付ける',
  chooseChat: 'チャットを開始',
  groupChatTitle: 'グループ: {id}',
  directChatTitle: 'ダイレクトチャット: {id}',
  directChat: 'ダイレクトチャット',
  groupChat: 'グループチャット',
  recipientPlaceholder: '送信先アカウントを入力',
  groupPlaceholder: 'グループ ID を入力',
  messagePlaceholder: 'メッセージを入力',
  sending: '送信中',
  customMessage: 'カスタムメッセージ',
  send: '送信',
  confirm: 'OK',
  orderNumber: '注文番号: {number}',
  orderQuantity: '数量: {count}',
  sampleProduct: 'ココアレモンミルクティー',
  orderDigest: '[注文メッセージ]',
  messageDigest: '[メッセージ]',
  unknownMessageDigest: '[不明なメッセージ]',
  imageDigest: '[画像]',
  requestNotFound: 'リクエスト URL が見つかりません（404）',
  unknownError: '不明なエラー',
  justNow: 'たった今',
  yesterday: '昨日',
  dayBeforeYesterday: '一昨日',
}

const ko: Record<MessageKey, string> = {
  language: '언어 선택',
  chatDemo: '채팅 데모',
  demoTools: '데모 도구',
  backToChats: '채팅 목록으로',
  backToHome: '홈으로',
  currentAccount: '현재 계정',
  online: '연결됨',
  offline: '연결 끊김',
  connecting: '연결 중',
  authRejected: '인증 실패',
  connectionFailed: '연결할 수 없습니다. API 주소를 확인한 후 다시 동기화하세요.',
  loginTitle: '채팅 시작하기',
  loginIntro: '계정으로 WuKongIM에 연결하세요.',
  loggingIn: '로그인 중…',
  welcomeChat: '모든 대화를 한곳에서',
  selectChatHint: '대화를 선택하거나 새 채팅을 시작하세요.',
  emptyChats: '아직 대화가 없습니다',
  emptyChatsHint: '오른쪽 상단 + 버튼으로 첫 채팅을 시작하세요.',
  chatsSyncFailed: '채팅 목록을 불러오지 못했습니다.',
  firstMessageHint: '인사를 건네 대화를 시작해 보세요.',
  loadingMessages: '불러오는 중…',
  historyStart: '대화의 시작',
  newMessages: '새 메시지 {count}개',
  jumpLatest: '최신 메시지로',
  sendFailed: '전송 실패',
  sendFailedDraft: '전송하지 못했습니다. 작성 중인 내용이 유지됩니다.',
  keyboardHint: 'Enter 전송 · Shift + Enter 줄바꿈',
  recipientLabel: '수신자 UID',
  groupLabel: '그룹 ID',
  openChatFailed: '채팅을 열 수 없습니다. ID를 확인하고 다시 시도하세요.',
  openingChat: '여는 중…',

  edit: '수정',
  edited: '수정됨',
  editingMessage: '메시지 수정 중',
  saveEdit: '변경 저장',
  cancelEdit: '취소',
  savingEdit: '저장 중…',
  retryEdit: '다시 시도',
  reloadEdit: '다시 불러오기',
  discardEdit: '저장하지 않은 변경 사항을 버릴까요? 계속 수정하려면 취소를 선택하세요.',
  editConflict: '이 메시지가 다른 기기에서 변경되었습니다. 위에는 최신 내용이 표시되며 작성 중인 초안은 유지됩니다. 확인 후 다시 저장하세요.',
  editFailed: '저장하지 못했습니다. 초안이 유지됩니다. 다시 시도해 주세요.',
  editNotFound: '이 메시지는 더 이상 존재하지 않습니다. 초안이 유지됩니다.',
  editOutcomeUnknown: '저장 결과가 확인되지 않았습니다. 초안을 변경하거나 편집을 종료하기 전에 동일한 내용으로 다시 시도하세요.',
  editReloadFailed: '최신 메시지를 불러오지 못했습니다. 다시 불러온 뒤 저장해 주세요. 초안은 유지됩니다.',
  messageSyncFailed: '메시지를 동기화하지 못했습니다. 채팅을 다시 열거나 다시 동기화하세요.',
  staleMessage: '메시지를 다시 불러와야 합니다',

  threadTitle: '스레드',
  replyInThread: '답글',
  threadSingleReply: '답글 1개',
  threadReplyCount: '답글 {count}개',
  closeThread: '스레드 닫기',
  threadEmptyHint: '아직 답글이 없습니다. 아래에서 스레드를 시작하세요.',
  threadReplyPlaceholder: '스레드에 답글 작성',
  sendReply: '답글 보내기',
  loadEarlierReplies: '이전 답글 불러오기',
  threadStart: '스레드 시작',
  threadSyncFailed: '스레드 답글을 불러오지 못했습니다. 다시 시도해 주세요.',

  appTitle: 'WuKongIM 데모',
  sdkVersion: 'WuKongIM 데모, SDK 버전: [v{version}]',
  logo: 'WuKongIM 로고',
  apiAddress: 'API 기본 URL',
  apiAddressPlaceholder: 'API 기본 URL 입력',
  username: '계정',
  usernamePlaceholder: '테스트 계정 UID 입력',
  password: '토큰',
  passwordPlaceholder: '테스트 계정 Web 토큰 입력',
  login: '로그인',
  existingTokenHint: '기본적으로 테스트 자격 증명을 생성하거나 업데이트합니다. 기존 Web 토큰을 사용하려면 선택을 해제하세요. 자격 증명은 현재 탭에만 유지됩니다.',
  createDemoCredentials: '데모 자격 증명 생성 또는 업데이트(테스트 계정 전용)',
  loginFailed: 'API URL, UID, 토큰 및 세션 스토리지 권한을 확인하세요. 서버가 데모 등록을 거부했을 수도 있습니다.',
  authenticationFailed: '인증 실패: 기존 Web 토큰을 확인하세요',
  resync: '다시 동기화',
  loadEarlier: '이전 메시지 불러오기',
  finishDraftBeforeSync: '다시 동기화하기 전에 현재 초안을 전송하거나 저장하세요.',
  logout: '로그아웃',
  chatList: '채팅',
  notConnected: '{uid} (연결 안 됨)',
  connected: '{uid} (연결됨)',
  connectedNode: '{uid} (연결됨 - 노드: {node})',
  disconnected: '{uid} (연결 끊김)',
  starProject: 'GitHub에서 스타 남기기',
  chooseChat: '새 채팅',
  groupChatTitle: '그룹: {id}',
  directChatTitle: '1:1 채팅: {id}',
  directChat: '1:1 채팅',
  groupChat: '그룹 채팅',
  recipientPlaceholder: '상대방 계정 입력',
  groupPlaceholder: '그룹 ID 입력',
  messagePlaceholder: '메시지 입력',
  sending: '전송 중',
  customMessage: '사용자 지정 메시지',
  send: '전송',
  confirm: '확인',
  orderNumber: '주문 번호: {number}',
  orderQuantity: '수량: {count}',
  sampleProduct: '코코아 레몬 밀크티',
  orderDigest: '[주문 메시지]',
  messageDigest: '[메시지]',
  unknownMessageDigest: '[알 수 없는 메시지]',
  imageDigest: '[이미지]',
  requestNotFound: '요청 URL을 찾을 수 없습니다 (404)',
  unknownError: '알 수 없는 오류',
  justNow: '방금',
  yesterday: '어제',
  dayBeforeYesterday: '그저께',
}

const es: Record<MessageKey, string> = {
  language: 'Idioma',
  chatDemo: 'Demo de chat',
  demoTools: 'Herramientas',
  backToChats: 'Volver a chats',
  backToHome: 'Inicio',
  currentAccount: 'Cuenta actual',
  online: 'Conectado',
  offline: 'Desconectado',
  connecting: 'Conectando',
  authRejected: 'Error de auth',
  connectionFailed: 'No se pudo conectar. Verifica la URL de la API y vuelve a sincronizar.',
  loginTitle: 'Bienvenido al chat',
  loginIntro: 'Conéctate a WuKongIM con tu cuenta.',
  loggingIn: 'Iniciando sesión…',
  welcomeChat: 'Tus conversaciones, en un solo lugar',
  selectChatHint: 'Elige una conversación o inicia un chat nuevo.',
  emptyChats: 'Aún no hay conversaciones',
  emptyChatsHint: 'Pulsa + para iniciar tu primer chat.',
  chatsSyncFailed: 'No se pudieron cargar los chats.',
  firstMessageHint: 'Envía un saludo para iniciar la conversación.',
  loadingMessages: 'Cargando…',
  historyStart: 'Inicio de la conversación',
  newMessages: '{count} mensajes nuevos',
  jumpLatest: 'Últimos mensajes',
  sendFailed: 'Error al enviar',
  sendFailedDraft: 'No se pudo enviar. Tu borrador se conservó.',
  keyboardHint: 'Enter para enviar · Shift + Enter para salto de línea',
  recipientLabel: 'UID del destinatario',
  groupLabel: 'ID del grupo',
  openChatFailed: 'No se pudo abrir este chat. Verifica el ID e inténtalo de nuevo.',
  openingChat: 'Abriendo…',

  edit: 'Editar',
  edited: 'Editado',
  editingMessage: 'Editando mensaje',
  saveEdit: 'Guardar',
  cancelEdit: 'Cancelar',
  savingEdit: 'Guardando…',
  retryEdit: 'Reintentar',
  reloadEdit: 'Recargar',
  discardEdit: '¿Descartar los cambios sin guardar? Elige Cancelar para seguir editando.',
  editConflict: 'Este mensaje cambió en otro dispositivo. Arriba se muestra la versión más reciente y tu borrador se conservó. Revísalo antes de volver a guardar.',
  editFailed: 'No se pudo guardar. Tu borrador se conservó. Inténtalo de nuevo.',
  editNotFound: 'Este mensaje ya no existe. Tu borrador se conservó.',
  editOutcomeUnknown: 'No se confirmó el resultado. Reintenta este mismo borrador antes de modificarlo o salir de la edición.',
  editReloadFailed: 'No se pudo cargar el mensaje más reciente. Recárgalo antes de volver a guardar; tu borrador se conservó.',
  messageSyncFailed: 'No se pudieron sincronizar los mensajes. Vuelve a abrir el chat o sincroniza de nuevo.',
  staleMessage: 'El mensaje debe recargarse',

  threadTitle: 'Hilo',
  replyInThread: 'Responder',
  threadSingleReply: '1 respuesta',
  threadReplyCount: '{count} respuestas',
  closeThread: 'Cerrar hilo',
  threadEmptyHint: 'Aún no hay respuestas. Inicia el hilo abajo.',
  threadReplyPlaceholder: 'Responder en el hilo',
  sendReply: 'Enviar respuesta',
  loadEarlierReplies: 'Cargar respuestas anteriores',
  threadStart: 'Inicio del hilo',
  threadSyncFailed: 'No se pudieron cargar las respuestas del hilo. Inténtalo de nuevo.',

  appTitle: 'Demo de WuKongIM',
  sdkVersion: 'Demo de WuKongIM, versión del SDK: [v{version}]',
  logo: 'Logo de WuKongIM',
  apiAddress: 'URL base de la API',
  apiAddressPlaceholder: 'Ingresa la URL base de la API',
  username: 'Cuenta',
  usernamePlaceholder: 'Ingresa un UID de cuenta de prueba',
  password: 'Token',
  passwordPlaceholder: 'Ingresa un token web de prueba',
  login: 'Iniciar sesión',
  existingTokenHint: 'Las credenciales de prueba se crean o actualizan por defecto. Desmarca la opción para usar un token web existente. Las credenciales se mantienen solo en esta pestaña.',
  createDemoCredentials: 'Crear o actualizar credenciales de demo (solo cuentas de prueba)',
  loginFailed: 'Verifica la URL de la API, el UID, el token y los permisos de almacenamiento de sesión. El servidor también puede rechazar el registro de demo.',
  authenticationFailed: 'Error de autenticación: verifica el token web existente',
  resync: 'Sincronizar de nuevo',
  loadEarlier: 'Cargar mensajes anteriores',
  finishDraftBeforeSync: 'Envía o guarda el borrador actual antes de volver a sincronizar.',
  logout: 'Cerrar sesión',
  chatList: 'Chats',
  notConnected: '{uid} (Sin conexión)',
  connected: '{uid} (Conectado)',
  connectedNode: '{uid} (Conectado - Nodo: {node})',
  disconnected: '{uid} (Desconectado)',
  starProject: 'Danos una estrella en GitHub',
  chooseChat: 'Nuevo chat',
  groupChatTitle: 'Grupo: {id}',
  directChatTitle: 'Chat directo: {id}',
  directChat: 'Chat directo',
  groupChat: 'Chat grupal',
  recipientPlaceholder: 'Ingresa la cuenta del destinatario',
  groupPlaceholder: 'Ingresa el ID del grupo',
  messagePlaceholder: 'Escribe un mensaje',
  sending: 'Enviando',
  customMessage: 'Mensaje personalizado',
  send: 'Enviar',
  confirm: 'Aceptar',
  orderNumber: 'Pedido: {number}',
  orderQuantity: 'Cantidad: {count}',
  sampleProduct: 'Té con leche de cacao y limón',
  orderDigest: '[Mensaje de pedido]',
  messageDigest: '[Mensaje]',
  unknownMessageDigest: '[Mensaje desconocido]',
  imageDigest: '[Imagen]',
  requestNotFound: 'URL de solicitud no encontrada (404)',
  unknownError: 'Error desconocido',
  justNow: 'Ahora mismo',
  yesterday: 'Ayer',
  dayBeforeYesterday: 'Anteayer',
}

const ptBR: Record<MessageKey, string> = {
  language: 'Idioma',
  chatDemo: 'Demo de chat',
  demoTools: 'Ferramentas',
  backToChats: 'Voltar aos chats',
  backToHome: 'Início',
  currentAccount: 'Conta atual',
  online: 'Conectado',
  offline: 'Desconectado',
  connecting: 'Conectando',
  authRejected: 'Falha de auth',
  connectionFailed: 'Não foi possível conectar. Verifique a URL da API e sincronize novamente.',
  loginTitle: 'Bem-vindo ao chat',
  loginIntro: 'Conecte-se ao WuKongIM com sua conta.',
  loggingIn: 'Entrando…',
  welcomeChat: 'Suas conversas em um só lugar',
  selectChatHint: 'Escolha uma conversa ou inicie um novo chat.',
  emptyChats: 'Nenhuma conversa ainda',
  emptyChatsHint: 'Use + para iniciar seu primeiro chat.',
  chatsSyncFailed: 'Não foi possível carregar os chats.',
  firstMessageHint: 'Diga olá para iniciar a conversa.',
  loadingMessages: 'Carregando…',
  historyStart: 'Início da conversa',
  newMessages: '{count} novas mensagens',
  jumpLatest: 'Últimas mensagens',
  sendFailed: 'Falha no envio',
  sendFailedDraft: 'Não foi possível enviar. Seu rascunho foi mantido.',
  keyboardHint: 'Enter para enviar · Shift + Enter para quebrar linha',
  recipientLabel: 'UID do destinatário',
  groupLabel: 'ID do grupo',
  openChatFailed: 'Não foi possível abrir este chat. Verifique o ID e tente novamente.',
  openingChat: 'Abrindo…',

  edit: 'Editar',
  edited: 'Editada',
  editingMessage: 'Editando mensagem',
  saveEdit: 'Salvar',
  cancelEdit: 'Cancelar',
  savingEdit: 'Salvando…',
  retryEdit: 'Tentar de novo',
  reloadEdit: 'Recarregar',
  discardEdit: 'Descartar alterações não salvas? Escolha Cancelar para continuar editando.',
  editConflict: 'Esta mensagem foi alterada em outro dispositivo. A versão mais recente aparece acima e seu rascunho foi mantido. Revise antes de salvar novamente.',
  editFailed: 'Não foi possível salvar. Seu rascunho foi mantido. Tente novamente.',
  editNotFound: 'Esta mensagem não está mais disponível. Seu rascunho foi mantido.',
  editOutcomeUnknown: 'O resultado não foi confirmado. Tente reenviar este mesmo rascunho antes de alterá-lo ou sair da edição.',
  editReloadFailed: 'Não foi possível carregar a mensagem mais recente. Recarregue antes de salvar novamente; seu rascunho foi mantido.',
  messageSyncFailed: 'Não foi possível sincronizar as mensagens. Reabra o chat ou sincronize novamente.',
  staleMessage: 'A mensagem precisa ser recarregada',

  threadTitle: 'Tópico',
  replyInThread: 'Responder',
  threadSingleReply: '1 resposta',
  threadReplyCount: '{count} respostas',
  closeThread: 'Fechar tópico',
  threadEmptyHint: 'Nenhuma resposta ainda. Inicie o tópico abaixo.',
  threadReplyPlaceholder: 'Responder no tópico',
  sendReply: 'Enviar resposta',
  loadEarlierReplies: 'Carregar respostas anteriores',
  threadStart: 'Início do tópico',
  threadSyncFailed: 'Não foi possível carregar as respostas do tópico. Tente novamente.',

  appTitle: 'Demo do WuKongIM',
  sdkVersion: 'Demo do WuKongIM, versão do SDK: [v{version}]',
  logo: 'Logo do WuKongIM',
  apiAddress: 'URL base da API',
  apiAddressPlaceholder: 'Digite a URL base da API',
  username: 'Conta',
  usernamePlaceholder: 'Digite um UID de conta de teste',
  password: 'Token',
  passwordPlaceholder: 'Digite um token web de teste',
  login: 'Entrar',
  existingTokenHint: 'As credenciais de teste são criadas ou atualizadas por padrão. Desmarque a opção para usar um token web existente. As credenciais permanecem apenas nesta aba.',
  createDemoCredentials: 'Criar ou atualizar credenciais de demo (somente contas de teste)',
  loginFailed: 'Verifique a URL da API, UID, token e permissões de armazenamento da sessão. O servidor também pode recusar o registro de demo.',
  authenticationFailed: 'Falha na autenticação: verifique o token web existente',
  resync: 'Sincronizar novamente',
  loadEarlier: 'Carregar mensagens anteriores',
  finishDraftBeforeSync: 'Envie ou salve o rascunho atual antes de sincronizar novamente.',
  logout: 'Sair',
  chatList: 'Chats',
  notConnected: '{uid} (Não conectado)',
  connected: '{uid} (Conectado)',
  connectedNode: '{uid} (Conectado - Nó: {node})',
  disconnected: '{uid} (Desconectado)',
  starProject: 'Dê uma estrela no GitHub',
  chooseChat: 'Novo chat',
  groupChatTitle: 'Grupo: {id}',
  directChatTitle: 'Chat direto: {id}',
  directChat: 'Chat direto',
  groupChat: 'Chat em grupo',
  recipientPlaceholder: 'Digite a conta do destinatário',
  groupPlaceholder: 'Digite o ID do grupo',
  messagePlaceholder: 'Digite uma mensagem',
  sending: 'Enviando',
  customMessage: 'Mensagem personalizada',
  send: 'Enviar',
  confirm: 'OK',
  orderNumber: 'Pedido: {number}',
  orderQuantity: 'Qtd.: {count}',
  sampleProduct: 'Chá com leite de cacau e limão',
  orderDigest: '[Mensagem de pedido]',
  messageDigest: '[Mensagem]',
  unknownMessageDigest: '[Mensagem desconhecida]',
  imageDigest: '[Imagem]',
  requestNotFound: 'URL da requisição não encontrada (404)',
  unknownError: 'Erro desconhecido',
  justNow: 'Agora',
  yesterday: 'Ontem',
  dayBeforeYesterday: 'Anteontem',
}

const ru: Record<MessageKey, string> = {
  language: 'Язык',
  chatDemo: 'Демо чата',
  demoTools: 'Инструменты',
  backToChats: 'К списку чатов',
  backToHome: 'На главную',
  currentAccount: 'Текущий аккаунт',
  online: 'В сети',
  offline: 'Нет связи',
  connecting: 'Подключение',
  authRejected: 'Ошибка входа',
  connectionFailed: 'Не удалось подключиться. Проверьте адрес API и повторите синхронизацию.',
  loginTitle: 'Добро пожаловать в чат',
  loginIntro: 'Подключитесь к WuKongIM с помощью аккаунта.',
  loggingIn: 'Вход…',
  welcomeChat: 'Все диалоги в одном месте',
  selectChatHint: 'Выберите диалог или начните новый чат.',
  emptyChats: 'Пока нет диалогов',
  emptyChatsHint: 'Нажмите +, чтобы начать первый чат.',
  chatsSyncFailed: 'Не удалось загрузить чаты.',
  firstMessageHint: 'Напишите первое сообщение, чтобы начать диалог.',
  loadingMessages: 'Загрузка…',
  historyStart: 'Начало диалога',
  newMessages: 'Новых сообщений: {count}',
  jumpLatest: 'К новым сообщениям',
  sendFailed: 'Ошибка отправки',
  sendFailedDraft: 'Не удалось отправить. Черновик сохранён.',
  keyboardHint: 'Enter — отправить · Shift + Enter — перенос строки',
  recipientLabel: 'UID получателя',
  groupLabel: 'ID группы',
  openChatFailed: 'Не удалось открыть чат. Проверьте ID и повторите попытку.',
  openingChat: 'Открытие…',

  edit: 'Изменить',
  edited: 'Изменено',
  editingMessage: 'Редактирование',
  saveEdit: 'Сохранить',
  cancelEdit: 'Отмена',
  savingEdit: 'Сохранение…',
  retryEdit: 'Повторить',
  reloadEdit: 'Обновить',
  discardEdit: 'Отменить несохранённые изменения? Нажмите «Отмена», чтобы продолжить редактирование.',
  editConflict: 'Сообщение изменено на другом устройстве. Выше показана актуальная версия, а ваш черновик сохранён. Проверьте текст перед повторным сохранением.',
  editFailed: 'Не удалось сохранить. Черновик сохранён. Повторите попытку.',
  editNotFound: 'Сообщение больше недоступно. Черновик сохранён.',
  editOutcomeUnknown: 'Результат сохранения не подтверждён. Повторите отправку этого же черновика, прежде чем менять текст или выходить из редактирования.',
  editReloadFailed: 'Не удалось загрузить последнюю версию сообщения. Обновите его перед сохранением; черновик сохранён.',
  messageSyncFailed: 'Не удалось синхронизировать сообщения. Откройте чат заново или повторите синхронизацию.',
  staleMessage: 'Сообщение нужно перезагрузить',

  threadTitle: 'Тред',
  replyInThread: 'Ответить',
  threadSingleReply: '1 ответ',
  threadReplyCount: 'Ответов: {count}',
  closeThread: 'Закрыть тред',
  threadEmptyHint: 'Ответов пока нет. Начните обсуждение ниже.',
  threadReplyPlaceholder: 'Ответить в треде',
  sendReply: 'Отправить',
  loadEarlierReplies: 'Загрузить ранние ответы',
  threadStart: 'Начало треда',
  threadSyncFailed: 'Не удалось загрузить ответы треда. Повторите попытку.',

  appTitle: 'Демо WuKongIM',
  sdkVersion: 'Демо WuKongIM, версия SDK: [v{version}]',
  logo: 'Логотип WuKongIM',
  apiAddress: 'Базовый URL API',
  apiAddressPlaceholder: 'Введите базовый URL API',
  username: 'Аккаунт',
  usernamePlaceholder: 'Введите UID тестового аккаунта',
  password: 'Токен',
  passwordPlaceholder: 'Введите Web-токен тестового аккаунта',
  login: 'Войти',
  existingTokenHint: 'По умолчанию тестовые учётные данные создаются или обновляются. Снимите флажок, чтобы использовать существующий Web-токен. Данные хранятся только в этой вкладке.',
  createDemoCredentials: 'Создать или обновить демо-данные (только тестовые аккаунты)',
  loginFailed: 'Проверьте URL API, UID, токен и доступ к sessionStorage. Сервер также может отклонить демо-регистрацию.',
  authenticationFailed: 'Ошибка аутентификации: проверьте существующий Web-токен',
  resync: 'Синхронизировать',
  loadEarlier: 'Загрузить ранние сообщения',
  finishDraftBeforeSync: 'Отправьте или сохраните текущий черновик перед повторной синхронизацией.',
  logout: 'Выйти',
  chatList: 'Чаты',
  notConnected: '{uid} (Не подключён)',
  connected: '{uid} (Подключён)',
  connectedNode: '{uid} (Подключён — узел: {node})',
  disconnected: '{uid} (Отключён)',
  starProject: 'Поставьте звезду на GitHub',
  chooseChat: 'Новый чат',
  groupChatTitle: 'Группа: {id}',
  directChatTitle: 'Личный чат: {id}',
  directChat: 'Личный чат',
  groupChat: 'Групповой чат',
  recipientPlaceholder: 'Введите аккаунт получателя',
  groupPlaceholder: 'Введите ID группы',
  messagePlaceholder: 'Введите сообщение',
  sending: 'Отправка',
  customMessage: 'Своё сообщение',
  send: 'Отправить',
  confirm: 'ОК',
  orderNumber: 'Заказ: {number}',
  orderQuantity: 'Кол-во: {count}',
  sampleProduct: 'Молочный чай с какао и лимоном',
  orderDigest: '[Сообщение о заказе]',
  messageDigest: '[Сообщение]',
  unknownMessageDigest: '[Неизвестное сообщение]',
  imageDigest: '[Изображение]',
  requestNotFound: 'Адрес запроса не найден (404)',
  unknownError: 'Неизвестная ошибка',
  justNow: 'Только что',
  yesterday: 'Вчера',
  dayBeforeYesterday: 'Позавчера',
}

export const messages: Record<Locale, Record<MessageKey, string>> = {
  en,
  'zh-CN': zhCN,
  'zh-TW': zhTW,
  ja,
  ko,
  es,
  'pt-BR': ptBR,
  ru,
}

// Interpolate only catalog placeholders; user values are never translated or evaluated.
export function translate(language: Locale, key: MessageKey, params: Record<string, string | number> = {}): string {
  const catalog = messages[language] ?? messages.en
  const template = catalog[key] ?? messages.en[key]
  return template.replace(/\{(\w+)\}/g, (placeholder, name: string) =>
    Object.prototype.hasOwnProperty.call(params, name) ? String(params[name]) : placeholder)
}

export function t(key: MessageKey, params?: Record<string, string | number>): string {
  return translate(getLocale(), key, params)
}

const dateFormatters = Object.fromEntries(SUPPORTED_LOCALES.map(language => [language, {
  time: new Intl.DateTimeFormat(language, { hour: '2-digit', minute: '2-digit', hourCycle: 'h23' }),
  weekday: new Intl.DateTimeFormat(language, { weekday: 'long' }),
  date: new Intl.DateTimeFormat(language, { year: 'numeric', month: 'numeric', day: 'numeric' }),
}])) as Record<Locale, Record<'time' | 'weekday' | 'date', Intl.DateTimeFormat>>

// Compare calendar days in the user's time zone, including month/year and DST boundaries.
export function formatConversationTime(timestamp: number, language: Locale = getLocale(), now = new Date()): string {
  const date = new Date(timestamp)
  const sameDay = (other: Date) => date.getFullYear() === other.getFullYear()
    && date.getMonth() === other.getMonth() && date.getDate() === other.getDate()
  const format = dateFormatters[language] ?? dateFormatters.en
  const time = format.time.format(date)
  const elapsed = now.getTime() - timestamp
  if (sameDay(now)) {
    return elapsed >= 0 && elapsed < 60_000 ? translate(language, 'justNow') : time
  }
  for (const days of [1, 2]) {
    const previous = new Date(now)
    previous.setDate(previous.getDate() - days)
    if (sameDay(previous)) {
      return `${translate(language, days === 1 ? 'yesterday' : 'dayBeforeYesterday')} ${time}`
    }
  }
  const day = elapsed > 0 && elapsed <= 7 * 24 * 60 * 60 * 1000
    ? format.weekday.format(date) : format.date.format(date)
  return `${day} ${time}`
}
