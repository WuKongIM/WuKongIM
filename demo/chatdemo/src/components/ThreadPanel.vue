<script setup lang="ts">
import { computed, nextTick, onUnmounted, reactive, ref, shallowRef, toRaw, watch } from 'vue'
import {
    Channel,
    Message,
    MessageContent,
    MessageStatus,
    MessageText,
    PullMode,
    SendPacket,
    SendackPacket,
    Setting,
    WKSDK,
} from 'wukongimjssdk'
import { t } from '../i18n'
import MessageUI from '../messages/Message.vue'
import { avatarURLForUID } from '../services/avatar'
import { MessageEditor, canEditMessage, sameMessage } from '../services/messageEditor'
import { threadChannelForRoot, type ThreadSummary } from '../services/thread'

const PAGE_SIZE = 20

const props = defineProps<{
    parentChannel: Channel
    rootMessage: Message
    summary?: ThreadSummary
    uid: string
    connected: boolean
}>()

const emit = defineEmits<{
    close: []
    'reply-acked': [message: Message]
}>()

const replies = shallowRef<Message[]>([])
const loading = ref(false)
const pulldowning = ref(false)
const pulldownFinished = ref(false)
const submitting = ref(false)
type ThreadSyncErrorKey = '' | 'threadSyncFailed' | 'sendFailedDraft'
const syncErrorKey = ref<ThreadSyncErrorKey>('')
const syncError = computed(() => syncErrorKey.value ? t(syncErrorKey.value) : '')
const nearBottom = ref(true)
const listRef = ref<HTMLElement | null>(null)
const composerRef = ref<HTMLTextAreaElement>()
const draftText = ref('')
const isComposing = ref(false)
const hasHandledEnter = ref(false)
const retryPackets = new Map<number, SendPacket>()

let disposed = false
let loadGeneration = 0

const threadChannel = computed(() => threadChannelForRoot(props.parentChannel, props.rootMessage.messageID))

const threadEditor = reactive(new MessageEditor())
const composerText = computed({
    get: () => threadEditor.target ? threadEditor.draft : draftText.value,
    set: value => {
        if (threadEditor.target) threadEditor.draft = value
        else draftText.value = value
    },
})

const editError = computed(() => {
    if (threadEditor.outcomeUnknown) return t('editOutcomeUnknown')
    if (threadEditor.needsReload) return t('editReloadFailed')
    if (['version_conflict', 'content_epoch_conflict'].includes(threadEditor.errorCode)) return t('editConflict')
    if (threadEditor.errorCode === 'message_not_found') return t('editNotFound')
    return threadEditor.errorCode ? t('editFailed') : ''
})

const displayReplyCount = computed(() => {
    const confirmedLocal = replies.value.filter(reply => reply.status === MessageStatus.Normal).length
    const count = Math.max(props.summary?.replyCount || 0, confirmedLocal)
    return count === 1 ? t('threadSingleReply') : t('threadReplyCount', { count })
})

const isOwnMessage = (message: Message): boolean => {
    return message.send || (!!props.uid && message.fromUID === props.uid)
}

const avatarCache = new WeakMap<Message, { uid: string; url: string }>()
const avatarForMessage = (message: Message): string => {
    const avatarUID = message.fromUID || (message.send ? props.uid : '') || ''
    const cached = avatarCache.get(message)
    if (cached?.uid === avatarUID) return cached.url
    const url = avatarURLForUID(avatarUID)
    avatarCache.set(message, { uid: avatarUID, url })
    return url
}

const scrollToBottom = () => {
    const generation = loadGeneration
    nextTick(() => {
        if (disposed || generation !== loadGeneration || !listRef.value) return
        listRef.value.scrollTop = listRef.value.scrollHeight
        nearBottom.value = true
    })
}

const mergeReplies = (existing: Message[], incoming: Message[]): Message[] => {
    const incomingByID = new Map<string, Message>()
    const incomingByClient = new Map<string, Message>()
    for (const item of incoming) {
        if (item.messageID) incomingByID.set(item.messageID, item)
        if (item.clientMsgNo) incomingByClient.set(item.clientMsgNo, item)
    }

    const merged: Message[] = []
    const usedIDs = new Set<string>()
    const usedClients = new Set<string>()

    for (const item of existing) {
        const replacement = (item.messageID && incomingByID.get(item.messageID))
            || (item.clientMsgNo && incomingByClient.get(item.clientMsgNo))
            || item
        if (replacement.messageID) usedIDs.add(replacement.messageID)
        if (replacement.clientMsgNo) usedClients.add(replacement.clientMsgNo)
        merged.push(replacement)
    }
    for (const item of incoming) {
        if ((item.messageID && usedIDs.has(item.messageID)) || (item.clientMsgNo && usedClients.has(item.clientMsgNo))) {
            continue
        }
        merged.push(item)
    }

    merged.sort((a, b) => {
        const aHasSeq = a.status === MessageStatus.Normal && a.messageSeq > 0
        const bHasSeq = b.status === MessageStatus.Normal && b.messageSeq > 0
        if (aHasSeq && bHasSeq) return a.messageSeq - b.messageSeq
        if (aHasSeq !== bHasSeq) return aHasSeq ? -1 : 1
        return a.clientSeq - b.clientSeq
    })
    return merged
}

const loadLatest = async (preserveScroll = false) => {
    const generation = ++loadGeneration
    const channel = toRaw(threadChannel.value)
    loading.value = !preserveScroll
    syncErrorKey.value = ''
    try {
        const synced = await WKSDK.shared().chatManager.syncMessages(channel, {
            limit: PAGE_SIZE,
            startMessageSeq: 0,
            endMessageSeq: 0,
            pullMode: PullMode.Up,
        })
        if (disposed || generation !== loadGeneration) return
        replies.value = mergeReplies(preserveScroll ? replies.value : [], synced)
        pulldownFinished.value = synced.length < PAGE_SIZE || synced[0]?.messageSeq === 1
        if (!preserveScroll || nearBottom.value) scrollToBottom()
    } catch (error: any) {
        if (disposed || generation !== loadGeneration) return
        if (error?.code !== 'cancelled') syncErrorKey.value = 'threadSyncFailed'
    } finally {
        if (!disposed && generation === loadGeneration) loading.value = false
    }
}

const loadEarlier = async () => {
    if (pulldowning.value || pulldownFinished.value || !replies.value.length) return
    const first = replies.value[0]
    if (!first || first.messageSeq <= 1) {
        pulldownFinished.value = true
        return
    }
    const generation = loadGeneration
    const channel = toRaw(threadChannel.value)
    const previousHeight = listRef.value?.scrollHeight || 0
    const previousTop = listRef.value?.scrollTop || 0
    pulldowning.value = true
    try {
        const older = await WKSDK.shared().chatManager.syncMessages(channel, {
            limit: PAGE_SIZE,
            startMessageSeq: first.messageSeq - 1,
            endMessageSeq: 0,
            pullMode: PullMode.Down,
        })
        if (disposed || generation !== loadGeneration) return
        if (older.length < PAGE_SIZE || older[0]?.messageSeq === 1) {
            pulldownFinished.value = true
        }
        if (older.length > 0) {
            const known = new Set(replies.value.map(item => item.messageID).filter(Boolean))
            replies.value = [...older.filter(item => !item.messageID || !known.has(item.messageID)), ...replies.value]
        }
        await nextTick()
        if (!disposed && generation === loadGeneration && listRef.value) {
            listRef.value.scrollTop = previousTop + listRef.value.scrollHeight - previousHeight
        }
    } catch (error: any) {
        if (!disposed && generation === loadGeneration && error?.code !== 'cancelled') {
            syncErrorKey.value = 'threadSyncFailed'
        }
    } finally {
        if (!disposed && generation === loadGeneration) pulldowning.value = false
    }
}

const handleScroll = (event: Event) => {
    const el = event.target as HTMLElement
    nearBottom.value = el.scrollHeight - el.clientHeight - el.scrollTop < 60
    if (el.scrollTop <= 80) void loadEarlier()
}

const leaveEdit = (): boolean => {
    if (!threadEditor.target) return true
    if (!threadEditor.leave(() => window.confirm(t('discardEdit')))) return false
    draftText.value = threadEditor.sendingDraft
    return true
}

const hasUnsavedEdit = (): boolean => {
    return !!threadEditor.target && (threadEditor.dirty || threadEditor.saving || threadEditor.outcomeUnknown)
}

const beginEdit = (message: Message) => {
    if (!canEditMessage(message, props.uid) || !leaveEdit()) return
    threadEditor.begin(toRaw(message), draftText.value)
    nextTick(() => composerRef.value?.focus())
}

const saveEdit = async () => {
    const saved = await threadEditor.save(
        (message, content) => WKSDK.shared().chatManager.updateMessage(toRaw(message), content),
        async message => {
            const page = await WKSDK.shared().chatManager.syncMessages(toRaw(threadChannel.value), {
                startMessageSeq: message.messageSeq,
                endMessageSeq: message.messageSeq + 1,
                pullMode: PullMode.Up,
                limit: 1,
            })
            const current = page.find(item => sameMessage(item, message))
            if (!current) throw new Error('Message no longer available')
            return current
        },
    )
    if (saved) draftText.value = threadEditor.sendingDraft
}

const sendContent = async (content: MessageContent): Promise<boolean> => {
    if (submitting.value || !props.connected) return false
    submitting.value = true
    syncErrorKey.value = ''
    try {
        await WKSDK.shared().chatManager.send(content, toRaw(threadChannel.value), Setting.fromUint8(0))
        return true
    } catch {
        syncErrorKey.value = 'sendFailedDraft'
        return false
    } finally {
        submitting.value = false
    }
}

const onSend = async () => {
    if (threadEditor.target) {
        await saveEdit()
        return
    }
    if (!draftText.value.trim()) return
    const draft = draftText.value
    if (await sendContent(new MessageText(draft)) && draftText.value === draft) {
        draftText.value = ''
    }
}

const retryReply = (reply: Message) => {
    const packet = retryPackets.get(reply.clientSeq)
    if (!props.connected || !packet || reply.status !== MessageStatus.Fail) return
    const manager = WKSDK.shared().chatManager
    manager.sendingQueues.set(packet.clientSeq, packet)
    replies.value = replies.value.map(item =>
        item.clientSeq === reply.clientSeq ? Object.assign(new Message(), item, { status: MessageStatus.Wait }) : item,
    )
    manager.sendSendPacket(packet)
}

const handleClose = () => {
    if (!leaveEdit()) return
    emit('close')
}

const onEnter = (event: KeyboardEvent) => {
    if (event.shiftKey) return
    if (hasHandledEnter.value || isComposing.value || event.isComposing) return
    void onSend()
}

const onKeydown = (event: KeyboardEvent) => {
    if (!isComposing.value && !event.isComposing) {
        if (!event.shiftKey) event.preventDefault()
        hasHandledEnter.value = false
        return
    }
    hasHandledEnter.value = true
}

const onIncomingMessage = (message: Message) => {
    if (!threadChannel.value.isEqual(message.channel)) return
    if (message.send && message.status === MessageStatus.Wait) {
        const packet = WKSDK.shared().chatManager.sendingQueues.get(message.clientSeq)
        if (packet) retryPackets.set(message.clientSeq, packet)
    }
    const index = replies.value.findIndex(item =>
        (message.clientMsgNo && item.clientMsgNo === message.clientMsgNo)
        || (!!message.messageID && item.messageID === message.messageID),
    )
    if (index >= 0) {
        replies.value = replies.value.map((item, i) => i === index ? message : item)
        return
    }
    const shouldFollow = message.send || nearBottom.value
    replies.value = [...replies.value, message]
    if (shouldFollow) scrollToBottom()
}

const onSendAck = (ack: SendackPacket) => {
    let ackedReply: Message | undefined
    let matched = false
    replies.value = replies.value.map(item => {
        if (item.clientSeq !== ack.clientSeq) return item
        matched = true
        const updated = Object.assign(new Message(), item)
        updated.status = ack.reasonCode === 1 ? MessageStatus.Normal : MessageStatus.Fail
        if (ack.reasonCode === 1) {
            retryPackets.delete(ack.clientSeq)
            updated.messageID = ack.messageID.toString()
            updated.messageSeq = ack.messageSeq
            ackedReply = updated
        }
        return updated
    })
    if (matched && ackedReply) emit('reply-acked', ackedReply)
}

const applyMessageUpdates = (updates: Message[]) => {
    const channel = threadChannel.value
    const relevant = updates.filter(item => channel.isEqual(item.channel))
    if (!relevant.length) return
    const replacements = new Map(relevant.map(item => [item.messageID, item]))
    replies.value = replies.value.map(item => replacements.get(item.messageID) || item)
}

const refreshReplies = async () => {
    await loadLatest(true)
}

watch(
    () => threadChannel.value.channelID,
    () => {
        replies.value = []
        pulldownFinished.value = false
        syncErrorKey.value = ''
        retryPackets.clear()
        draftText.value = ''
        threadEditor.target = undefined
        threadEditor.errorCode = ''
        void loadLatest(false)
    },
    { immediate: true },
)

onUnmounted(() => {
    disposed = true
    loadGeneration++
    retryPackets.clear()
})

defineExpose({
    leaveEdit,
    hasUnsavedEdit,
    onIncomingMessage,
    onSendAck,
    applyMessageUpdates,
    refreshReplies,
})
</script>

<template>
    <aside class="thread-panel" role="complementary" :aria-label="t('threadTitle')">
        <header class="thread-header">
            <div class="thread-heading">
                <h2>{{ t('threadTitle') }}</h2>
                <small>{{ displayReplyCount }}</small>
            </div>
            <button type="button" class="icon-button thread-close" :aria-label="t('closeThread')" @click="handleClose">×</button>
        </header>

        <div class="thread-root-card">
            <img class="thread-avatar" :src="avatarForMessage(rootMessage)" alt="" />
            <div class="thread-root-body">
                <span class="thread-sender">{{ rootMessage.fromUID || uid }}</span>
                <div class="thread-root-bubble"><MessageUI :message="rootMessage" /></div>
            </div>
        </div>

        <div v-if="syncError" class="thread-notice" role="alert">
            <span>{{ syncError }}</span>
            <button type="button" @click="loadLatest(true)">{{ t('retryEdit') }}</button>
        </div>

        <div ref="listRef" class="thread-message-list" :aria-busy="loading || pulldowning" @scroll="handleScroll">
            <div class="thread-history-control">
                <button v-if="replies.length && !pulldownFinished" type="button" :disabled="pulldowning" @click="loadEarlier">
                    {{ t(pulldowning ? 'loadingMessages' : 'loadEarlierReplies') }}
                </button>
                <span v-else>{{ t(loading || pulldowning ? 'loadingMessages' : 'threadStart') }}</span>
            </div>

            <div v-if="!replies.length && !loading && !syncError" class="thread-empty">{{ t('threadEmptyHint') }}</div>

            <div
                v-for="reply in replies"
                :key="reply.clientMsgNo || reply.messageID"
                class="thread-message"
                :class="{ right: isOwnMessage(reply) }"
            >
                <img class="thread-avatar" :src="avatarForMessage(reply)" alt="" />
                <div class="thread-message-body">
                    <span v-if="!isOwnMessage(reply)" class="thread-sender">{{ reply.fromUID }}</span>
                    <div class="thread-bubble" :class="{ right: isOwnMessage(reply) }">
                        <MessageUI :message="reply" />
                    </div>
                    <div v-if="isOwnMessage(reply)" class="thread-message-meta">
                        <span v-if="reply.status === MessageStatus.Wait" class="thread-status">{{ t('sending') }}…</span>
                        <span v-if="reply.status === MessageStatus.Fail" class="thread-status thread-failed" role="status">{{ t('sendFailed') }}</span>
                        <button
                            v-if="reply.status === MessageStatus.Fail && retryPackets.has(reply.clientSeq)"
                            type="button"
                            :disabled="!connected"
                            @click="retryReply(reply)"
                        >{{ t('retryEdit') }}</button>
                        <button
                            v-if="canEditMessage(reply, uid)"
                            type="button"
                            class="thread-edit-button"
                            :disabled="threadEditor.saving || threadEditor.outcomeUnknown"
                            @click="beginEdit(reply)"
                        >{{ t('edit') }}</button>
                    </div>
                </div>
            </div>
        </div>

        <div v-if="threadEditor.target" class="thread-edit-banner" role="status">
            <strong>{{ t('editingMessage') }}</strong>
            <span v-if="editError" role="alert">{{ editError }}</span>
        </div>

        <div class="thread-footer">
            <div class="thread-composer">
                <textarea
                    ref="composerRef"
                    rows="2"
                    :aria-label="threadEditor.target ? t('editingMessage') : t('threadReplyPlaceholder')"
                    :placeholder="t('threadReplyPlaceholder')"
                    v-model="composerText"
                    :readonly="threadEditor.saving || threadEditor.outcomeUnknown"
                    @keyup.enter="onEnter"
                    @keydown.enter="onKeydown"
                    @compositionstart="isComposing = true"
                    @compositionend="isComposing = false"
                ></textarea>
                <div class="thread-composer-actions">
                    <template v-if="threadEditor.target">
                        <button type="button" :disabled="threadEditor.saving || threadEditor.outcomeUnknown" @click="leaveEdit">{{ t('cancelEdit') }}</button>
                        <button type="button" class="primary" :disabled="!threadEditor.canSave" @click="saveEdit">
                            {{ t(threadEditor.saving ? 'savingEdit' : threadEditor.needsReload ? 'reloadEdit' : threadEditor.outcomeUnknown ? 'retryEdit' : 'saveEdit') }}
                        </button>
                    </template>
                    <button v-else type="button" class="primary" :disabled="!draftText.trim() || !connected || submitting" @click="onSend">
                        {{ t('sendReply') }}
                    </button>
                </div>
            </div>
        </div>
    </aside>
</template>

<style scoped>
.thread-panel { width: 380px; flex-shrink: 0; border-left: 1px solid var(--line); display: flex; flex-direction: column; background: var(--surface); min-height: 0; }
.thread-header { display: flex; align-items: center; justify-content: space-between; gap: 10px; padding: 14px 18px; border-bottom: 1px solid var(--line); flex-shrink: 0; }
.thread-heading { min-width: 0; }
.thread-heading h2 { margin: 0; font-size: 16px; overflow-wrap: break-word; }
.thread-heading small { display: block; color: var(--muted); font-size: 12px; margin-top: 2px; }
.thread-close { width: 32px; height: 32px; flex-shrink: 0; border: 0; background: transparent; font-size: 24px; line-height: 1; display: inline-flex; align-items: center; justify-content: center; padding: 0; }
.thread-root-card { display: flex; align-items: flex-start; gap: 10px; padding: 14px 18px; border-bottom: 1px solid var(--line); background: var(--sidebar); flex-shrink: 0; max-height: 180px; overflow-y: auto; }
.thread-root-body { min-width: 0; flex: 1; }
.thread-root-bubble { padding: 8px 12px; border-radius: 10px; background: var(--surface); border: 1px solid var(--line); }
.thread-notice { display: flex; align-items: center; justify-content: space-between; flex-wrap: wrap; gap: 6px 10px; padding: 10px 16px; font-size: 12px; background: var(--notice); color: var(--notice-text); flex-shrink: 0; }
.thread-notice span { min-width: 0; flex: 1; overflow-wrap: break-word; }
.thread-notice button { border: 0; background: transparent; color: var(--accent); font-size: 12px; padding: 2px 4px; flex-shrink: 0; }
.thread-message-list { flex: 1; min-height: 0; overflow-y: auto; padding: 14px 16px 20px; background: var(--chat-background); overscroll-behavior: contain; overflow-anchor: none; }
.thread-history-control { text-align: center; padding: 2px 0 14px; font-size: 12px; color: var(--muted); }
.thread-history-control button { border: 0; background: transparent; color: var(--muted); font-size: 12px; }
.thread-empty { text-align: center; color: var(--muted); font-size: 13px; margin: 24px 8px; overflow-wrap: break-word; }
.thread-message { display: flex; align-items: flex-start; gap: 8px; margin-bottom: 16px; }
.thread-message.right { flex-direction: row-reverse; }
.thread-avatar { width: 28px; height: 28px; border-radius: 9px; flex-shrink: 0; margin-top: 2px; }
.thread-message-body { min-width: 0; max-width: calc(100% - 44px); }
.thread-sender { display: block; margin: 0 0 4px 2px; color: var(--muted); font-size: 11px; overflow-wrap: anywhere; }
.thread-bubble { padding: 10px 13px; border-radius: 4px 14px 14px; background: var(--surface); border: 1px solid var(--line); }
.thread-bubble.right { background: var(--sent); border-color: transparent; border-radius: 14px 4px 14px 14px; }
.thread-message-meta { display: flex; flex-wrap: wrap; justify-content: flex-end; align-items: center; gap: 4px 8px; min-height: 22px; font-size: 11px; color: var(--muted); }
.thread-message-meta button { background: transparent; border: 0; padding: 2px; color: var(--muted); font-size: 11px; }
.thread-message-meta button:hover { color: var(--accent); }
.thread-failed { color: var(--danger); }
.thread-edit-banner { padding: 10px 16px; font-size: 12px; background: var(--notice); color: var(--notice-text); display: flex; flex-wrap: wrap; gap: 6px 12px; flex-shrink: 0; overflow-wrap: break-word; }
.thread-footer { padding: 10px 14px max(14px, env(safe-area-inset-bottom)); border-top: 1px solid var(--line); background: var(--surface); flex-shrink: 0; }
.thread-composer { border: 1px solid var(--line); border-radius: 14px; background: var(--surface); padding: 10px 12px 8px; }
.thread-composer:focus-within { border-color: var(--accent); }
.thread-composer textarea { display: block; width: 100%; resize: none; border: 0; padding: 0; min-height: 44px; max-height: 150px; background: transparent; color: var(--text); font-size: 14px; line-height: 1.5; outline: none; }
.thread-composer-actions { display: flex; flex-wrap: wrap; justify-content: flex-end; gap: 8px; margin-top: 6px; }
@media (max-width: 900px) {
    .thread-panel { position: absolute; inset: 0; width: 100%; z-index: 15; border-left: 0; }
    .thread-composer textarea { font-size: 16px; }
}
</style>
