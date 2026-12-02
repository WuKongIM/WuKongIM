import {
    Channel,
    ChannelTypeGroup,
    ChannelTypePerson,
    Message,
    MessageContentType,
    MessageStatus,
    MessageText,
} from 'wukongimjssdk'

/** Derived channel type for native WuKongIM v3 Message Threads. */
export const ChannelTypeThread = 13

/** Maximum encoded UTF-8 byte length allowed for a Thread ChannelID. */
export const MAX_THREAD_CHANNEL_ID_BYTES = 1024

/** Maximum root_message_ids sent in one batch /channel/thread/summaries request. */
export const THREAD_SUMMARY_BATCH_SIZE = 100

const MAX_UINT64 = 18446744073709551615n
const CANONICAL_DECIMAL_RE = /^[1-9][0-9]*$/
const BASE64_RAW_URL_RE = /^[A-Za-z0-9_-]+$/
const THREAD_PREFIX = 't1'

const utf8Encoder = new TextEncoder()
const utf8Decoder = new TextDecoder('utf-8', { fatal: true })

/** Decoded identity of a canonical t1 thread channel. */
export interface ParsedThreadChannel {
    parentChannelID: string
    parentChannelType: number
    rootMessageID: string
}

/** Client summary state for one root message's thread in a parent conversation. */
export interface ThreadSummary {
    rootMessageID: string
    threadChannelID: string
    threadChannelType: number
    replyCount: number
    lastReplySeq: number
    lastReply?: Message
    seenKeys?: readonly string[]
}

/** Validate whether value is a canonical non-zero decimal uint64 string. */
export function isCanonicalUint64ID(value: string): boolean {
    if (typeof value !== 'string' || !CANONICAL_DECIMAL_RE.test(value)) return false
    try {
        const parsed = BigInt(value)
        return parsed > 0n && parsed <= MAX_UINT64
    } catch {
        return false
    }
}

/** Check whether channel can host message threads (Person/DM or Group). */
export function isSupportedThreadParent(channel: Channel | undefined): boolean {
    if (!channel || !channel.channelID) return false
    if (channel.channelType !== ChannelTypePerson && channel.channelType !== ChannelTypeGroup) return false
    return !channel.channelID.startsWith(`${THREAD_PREFIX}/`)
}

function encodeBytesToBase64RawURL(bytes: Uint8Array): string {
    let binary = ''
    for (let i = 0; i < bytes.length; i++) {
        binary += String.fromCharCode(bytes[i])
    }
    return btoa(binary).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '')
}

function decodeBase64RawURLToBytes(encoded: string): Uint8Array | undefined {
    if (!encoded || !BASE64_RAW_URL_RE.test(encoded) || encoded.length % 4 === 1) return undefined
    const padded = encoded.replace(/-/g, '+').replace(/_/g, '/') + '='.repeat((4 - (encoded.length % 4)) % 4)
    try {
        const binary = atob(padded)
        const bytes = new Uint8Array(binary.length)
        for (let i = 0; i < binary.length; i++) {
            bytes[i] = binary.charCodeAt(i)
        }
        // Reject non-canonical trailing bits so encoding is injective.
        if (encodeBytesToBase64RawURL(bytes) !== encoded) return undefined
        return bytes
    } catch {
        return undefined
    }
}

/** Encode a parent channel and canonical root message ID into a t1 thread channel ID. */
export function encodeThreadChannelID(parentChannel: Channel, rootMessageID: string): string {
    if (!isSupportedThreadParent(parentChannel)) {
        throw new Error('Unsupported thread parent channel')
    }
    if (!isCanonicalUint64ID(rootMessageID)) {
        throw new Error('Invalid thread root message ID')
    }
    const parentBytes = utf8Encoder.encode(parentChannel.channelID)
    const encodedParent = encodeBytesToBase64RawURL(parentBytes)
    const threadID = `${THREAD_PREFIX}/${parentChannel.channelType}/${rootMessageID}/${encodedParent}`
    if (utf8Encoder.encode(threadID).length > MAX_THREAD_CHANNEL_ID_BYTES) {
        throw new Error('Encoded thread channel ID exceeds 1024 bytes')
    }
    return threadID
}

/** Build the Channel handle for a root message's thread. */
export function threadChannelForRoot(parentChannel: Channel, rootMessageID: string): Channel {
    return new Channel(encodeThreadChannelID(parentChannel, rootMessageID), ChannelTypeThread)
}

/** Parse and strictly validate a t1 thread channel ID, returning undefined if invalid. */
export function parseThreadChannelID(channelID: string): ParsedThreadChannel | undefined {
    if (typeof channelID !== 'string' || !channelID) return undefined
    if (utf8Encoder.encode(channelID).length > MAX_THREAD_CHANNEL_ID_BYTES) return undefined
    const parts = channelID.split('/')
    if (parts.length !== 4 || parts[0] !== THREAD_PREFIX) return undefined

    const parentChannelType = parts[1] === '1' ? ChannelTypePerson : parts[1] === '2' ? ChannelTypeGroup : 0
    if (!parentChannelType) return undefined

    const rootMessageID = parts[2]
    if (!isCanonicalUint64ID(rootMessageID)) return undefined

    const bytes = decodeBase64RawURLToBytes(parts[3])
    if (!bytes || bytes.length === 0) return undefined

    let parentChannelID = ''
    try {
        parentChannelID = utf8Decoder.decode(bytes)
    } catch {
        return undefined
    }
    if (!parentChannelID || parentChannelID.startsWith(`${THREAD_PREFIX}/`)) return undefined

    return { parentChannelID, parentChannelType, rootMessageID }
}

/** Determine whether a parent timeline message can host replies in a thread. */
export function canStartThread(message: Message, parentChannel: Channel | undefined): boolean {
    if (!isSupportedThreadParent(parentChannel)) return false
    if (message.status !== MessageStatus.Normal || !isCanonicalUint64ID(message.messageID)) return false
    if (message.header.noPersist || message.header.syncOnce || message.setting.streamOn) return false
    if (message.isDeleted || message.remoteExtra?.revoke) return false
    return message.contentType !== MessageContentType.cmd
}

function mergeSeenKeys(existing: readonly string[] | undefined, candidateKeys: readonly string[]): string[] {
    const merged = new Set(existing || [])
    for (const key of candidateKeys) {
        if (key) merged.add(key)
    }
    return [...merged]
}

function replySeenKeys(message: Message): string[] {
    const keys: string[] = []
    if (isCanonicalUint64ID(message.messageID)) keys.push(`id:${message.messageID}`)
    if (message.clientMsgNo) keys.push(`client:${message.clientMsgNo}`)
    return keys
}

/** Merge authoritative server batch summaries into existing state for queried roots. */
export function mergeServerSummaries(
    existing: Record<string, ThreadSummary>,
    queriedRootIDs: readonly string[],
    serverSummaries: readonly ThreadSummary[],
): Record<string, ThreadSummary> {
    const next: Record<string, ThreadSummary> = { ...existing }
    const returnedByRoot = new Map<string, ThreadSummary>()
    for (const item of serverSummaries) {
        if (isCanonicalUint64ID(item.rootMessageID)) {
            returnedByRoot.set(item.rootMessageID, item)
        }
    }
    for (const rootID of queriedRootIDs) {
        if (!isCanonicalUint64ID(rootID)) continue
        const incoming = returnedByRoot.get(rootID)
        if (!incoming || incoming.replyCount <= 0) {
            delete next[rootID]
            continue
        }
        const prev = existing[rootID]
        const seenKeys = incoming.lastReply
            ? mergeSeenKeys(prev?.seenKeys, replySeenKeys(incoming.lastReply))
            : prev?.seenKeys
        next[rootID] = { ...incoming, seenKeys }
    }
    return next
}

/** Apply an acknowledged realtime or sent thread reply to parent summary state. */
export function applyRealtimeThreadMessage(
    existing: Record<string, ThreadSummary>,
    parentChannel: Channel,
    message: Message,
): Record<string, ThreadSummary> {
    if (!isSupportedThreadParent(parentChannel)) return existing
    if (message.channel.channelType !== ChannelTypeThread) return existing
    if (message.status !== MessageStatus.Normal || message.header.noPersist || message.header.syncOnce) return existing

    const parsed = parseThreadChannelID(message.channel.channelID)
    if (!parsed) return existing
    if (parsed.parentChannelType !== parentChannel.channelType || parsed.parentChannelID !== parentChannel.channelID) {
        return existing
    }

    const keys = replySeenKeys(message)
    const prev = existing[parsed.rootMessageID]
    const alreadySeen = !!prev?.seenKeys?.some(key => keys.includes(key))
    const incomingSeq = typeof message.messageSeq === 'number' && message.messageSeq > 0 ? message.messageSeq : 0
    const nextLastReplySeq = Math.max(prev?.lastReplySeq || 0, incomingSeq)
    const shouldReplaceLastReply = !prev?.lastReply || incomingSeq === 0 || incomingSeq >= (prev.lastReplySeq || 0)

    const updated: ThreadSummary = {
        rootMessageID: parsed.rootMessageID,
        threadChannelID: message.channel.channelID,
        threadChannelType: ChannelTypeThread,
        replyCount: prev ? (alreadySeen ? prev.replyCount : prev.replyCount + 1) : 1,
        lastReplySeq: nextLastReplySeq,
        lastReply: shouldReplaceLastReply ? message : prev.lastReply,
        seenKeys: mergeSeenKeys(prev?.seenKeys, keys),
    }
    return { ...existing, [parsed.rootMessageID]: updated }
}

/** Update lastReply in summary state when the latest reply in a thread is edited. */
export function applyThreadReplyEdit(
    existing: Record<string, ThreadSummary>,
    parentChannel: Channel,
    editedReply: Message,
): Record<string, ThreadSummary> {
    if (!isSupportedThreadParent(parentChannel) || editedReply.channel.channelType !== ChannelTypeThread) return existing
    const parsed = parseThreadChannelID(editedReply.channel.channelID)
    if (!parsed) return existing
    if (parsed.parentChannelType !== parentChannel.channelType || parsed.parentChannelID !== parentChannel.channelID) {
        return existing
    }
    const current = existing[parsed.rootMessageID]
    if (!current?.lastReply || current.lastReply.messageID !== editedReply.messageID) return existing
    return {
        ...existing,
        [parsed.rootMessageID]: {
            ...current,
            lastReply: editedReply,
        },
    }
}

/** Format a compact preview string for a summary's latest reply message. */
export function threadSummaryDigest(message: Message | undefined, fallback = ''): string {
    if (!message || !message.content) return fallback
    if (message.contentType === MessageContentType.text) {
        const text = (message.content as MessageText).text?.trim()
        return text || fallback
    }
    const digest = (message.content as { conversationDigest?: string }).conversationDigest?.trim()
    return digest || fallback
}

/** Deduplicate valid root IDs and fetch summaries in chunks of at most 100 IDs. */
export async function collectThreadSummaries(
    rootMessageIDs: readonly string[],
    fetchBatch: (batch: string[]) => Promise<ThreadSummary[]>,
): Promise<ThreadSummary[]> {
    const uniqueIDs: string[] = []
    const seen = new Set<string>()
    for (const id of rootMessageIDs) {
        if (!isCanonicalUint64ID(id) || seen.has(id)) continue
        seen.add(id)
        uniqueIDs.push(id)
    }
    if (!uniqueIDs.length) return []

    const results: ThreadSummary[] = []
    for (let offset = 0; offset < uniqueIDs.length; offset += THREAD_SUMMARY_BATCH_SIZE) {
        const batch = uniqueIDs.slice(offset, offset + THREAD_SUMMARY_BATCH_SIZE)
        const batchSummaries = await fetchBatch(batch)
        results.push(...batchSummaries)
    }
    return results
}
