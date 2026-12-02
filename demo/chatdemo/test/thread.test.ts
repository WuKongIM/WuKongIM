import assert from 'node:assert/strict'
import test from 'node:test'
import {
    Channel,
    ChannelTypeGroup,
    ChannelTypePerson,
    Message,
    MessageContent,
    MessageStatus,
    MessageText,
    Setting,
    WKSDK,
} from 'wukongimjssdk'
import {
    ChannelTypeThread,
    MAX_THREAD_CHANNEL_ID_BYTES,
    THREAD_SUMMARY_BATCH_SIZE,
    applyRealtimeThreadMessage,
    applyThreadReplyEdit,
    canStartThread,
    collectThreadSummaries,
    encodeThreadChannelID,
    mergeServerSummaries,
    parseThreadChannelID,
    threadChannelForRoot,
    threadSummaryDigest,
    type ThreadSummary,
} from '../src/services/thread.ts'

const sdk = WKSDK.shared()
;(sdk.receiptManager as any).timer.unref()

function persistentMessage(overrides: Partial<Message> = {}): Message {
    return Object.assign(new Message(), {
        messageID: '987654321',
        clientMsgNo: 'client-root-1',
        messageSeq: 1,
        fromUID: 'alice',
        channel: new Channel('team-room', ChannelTypeGroup),
        status: MessageStatus.Normal,
        content: new MessageText('Root body'),
        contentVersion: '0',
        contentEpoch: '1',
        ...overrides,
    })
}

function makeReply(overrides: Partial<Message> = {}): Message {
    return Object.assign(new Message(), {
        messageID: '987654999',
        clientMsgNo: 'client-reply-1',
        messageSeq: 1,
        fromUID: 'bob',
        channel: new Channel('t1/2/987654321/dGVhbS1yb29t', ChannelTypeThread),
        status: MessageStatus.Normal,
        content: new MessageText('First reply'),
        contentVersion: '0',
        contentEpoch: '1',
        ...overrides,
    })
}

test('ChannelTypeThread equals 13 and batch limit is at most 100', () => {
    assert.equal(ChannelTypeThread, 13)
    assert.equal(THREAD_SUMMARY_BATCH_SIZE, 100)
    assert.equal(MAX_THREAD_CHANNEL_ID_BYTES, 1024)
})

test('encodeThreadChannelID matches Go base64.RawURLEncoding vector and round-trips Person, Group, Unicode, and uint64 IDs', () => {
    const groupParent = new Channel('team-room', ChannelTypeGroup)
    const encodedGroup = encodeThreadChannelID(groupParent, '987654321')
    assert.equal(encodedGroup, 't1/2/987654321/dGVhbS1yb29t')
    assert.deepEqual(parseThreadChannelID(encodedGroup), {
        parentChannelID: 'team-room',
        parentChannelType: ChannelTypeGroup,
        rootMessageID: '987654321',
    })

    const dmParent = new Channel('bob', ChannelTypePerson)
    const maxUint64 = '18446744073709551615'
    const dmThread = threadChannelForRoot(dmParent, maxUint64)
    assert.equal(dmThread.channelType, ChannelTypeThread)
    assert.deepEqual(parseThreadChannelID(dmThread.channelID), {
        parentChannelID: 'bob',
        parentChannelType: ChannelTypePerson,
        rootMessageID: maxUint64,
    })

    for (const specialID of ['项目组/讨论-🚀', 'user+plus/slash=eq']) {
        const encoded = encodeThreadChannelID(new Channel(specialID, ChannelTypeGroup), '42')
        assert.ok(!encoded.includes('='), 'base64url encoding must be unpadded')
        assert.deepEqual(parseThreadChannelID(encoded), {
            parentChannelID: specialID,
            parentChannelType: ChannelTypeGroup,
            rootMessageID: '42',
        })
    }
})

test('encodeThreadChannelID rejects nested threads, invalid parents, invalid uint64 root IDs, and >1024B overflows', () => {
    assert.throws(() => encodeThreadChannelID(new Channel('t1/2/1/YWJj', ChannelTypeThread), '2'))
    assert.throws(() => encodeThreadChannelID(new Channel('t1/2/1/YWJj', ChannelTypeGroup), '2'))
    assert.throws(() => encodeThreadChannelID(new Channel('room', 0), '2'))
    assert.throws(() => encodeThreadChannelID(new Channel('room', 3), '2'))
    assert.throws(() => encodeThreadChannelID(new Channel('', ChannelTypeGroup), '2'))
    for (const badRoot of ['', '0', '01', '-1', '12a', '1.5', '18446744073709551616', '99999999999999999999']) {
        assert.throws(() => encodeThreadChannelID(new Channel('room', ChannelTypeGroup), badRoot), `root ${badRoot} must fail`)
    }
    const longChannelID = 'a'.repeat(800)
    assert.throws(() => encodeThreadChannelID(new Channel(longChannelID, ChannelTypeGroup), '12345'))
})

test('parseThreadChannelID rejects malformed prefixes, segments, padding, non-canonical bits, and invalid UTF-8', () => {
    const tooLongEncoded = `t1/2/1/${'Y'.repeat(MAX_THREAD_CHANNEL_ID_BYTES)}`
    for (const bad of [
        '',
        't2/2/1/dGVhbS1yb29t',
        't1/2/1',
        't1/2/1/a/extra',
        't1/3/1/dGVhbS1yb29t',
        't1/2/0/dGVhbS1yb29t',
        't1/2/01/dGVhbS1yb29t',
        't1/2/18446744073709551616/dGVhbS1yb29t',
        't1/2/1/',
        't1/2/1/YWI=', // padded base64
        't1/2/1/ab+c', // non-url base64
        't1/2/1/Zm8/', // non-url base64
        't1/2/1/Z',    // invalid base64 length mod 4 == 1
        't1/2/1/YH',   // non-zero unused padding bits (0x60 followed by non-zero bits)
        't1/2/1/_w',   // 0xff invalid UTF-8
        't1/2/1/dDEvMi8xL2FXSGo', // nested "t1/2/1/aWHj" decoded
        tooLongEncoded,
    ]) {
        assert.equal(parseThreadChannelID(bad), undefined, `expected invalid: ${bad}`)
    }
})

test('canStartThread allows acknowledged persistent messages in Person/Group and rejects transient/revoked/nested', () => {
    const group = new Channel('team-room', ChannelTypeGroup)
    const dm = new Channel('bob', ChannelTypePerson)

    // Allowed for own & peer text and custom messages
    assert.equal(canStartThread(persistentMessage({ fromUID: 'alice' }), group), true)
    assert.equal(canStartThread(persistentMessage({ fromUID: 'bob' }), group), true)
    assert.equal(canStartThread(persistentMessage({ channel: dm, fromUID: 'bob', content: Object.assign(new MessageContent(), { contentType: 2 }) }), dm), true)

    // Rejected cases
    assert.equal(canStartThread(persistentMessage(), new Channel('t1/2/1/YQ', ChannelTypeThread)), false)
    assert.equal(canStartThread(persistentMessage(), new Channel('', ChannelTypeGroup)), false)
    for (const mutate of [
        (m: Message) => { m.status = MessageStatus.Wait },
        (m: Message) => { m.status = MessageStatus.Fail },
        (m: Message) => { m.messageID = '' },
        (m: Message) => { m.messageID = '0' },
        (m: Message) => { m.header.noPersist = true },
        (m: Message) => { m.header.syncOnce = true },
        (m: Message) => { m.setting = Setting.fromUint8(2) },
        (m: Message) => { m.isDeleted = true },
        (m: Message) => { m.remoteExtra.revoke = true },
        (m: Message) => { m.content = Object.assign(new MessageContent(), { contentType: 99 }) },
    ]) {
        const m = persistentMessage()
        mutate(m)
        assert.equal(canStartThread(m, group), false)
    }
})

test('mergeServerSummaries, applyRealtimeThreadMessage, and applyThreadReplyEdit maintain consistent state', () => {
    const parent = new Channel('team-room', ChannelTypeGroup)
    const initial: Record<string, ThreadSummary> = {
        '100': {
            rootMessageID: '100',
            threadChannelID: encodeThreadChannelID(parent, '100'),
            threadChannelType: ChannelTypeThread,
            replyCount: 1,
            lastReplySeq: 1,
            lastReply: makeReply({ messageID: '500', messageSeq: 1 }),
        },
        '987654321': {
            rootMessageID: '987654321',
            threadChannelID: encodeThreadChannelID(parent, '987654321'),
            threadChannelType: ChannelTypeThread,
            replyCount: 1,
            lastReplySeq: 1,
        },
    }

    // Queried 987654321 omitted by server (e.g. 0 persistent replies), unqueried 100 preserved
    const merged = mergeServerSummaries(initial, ['987654321', '200'], [{
        rootMessageID: '200',
        threadChannelID: encodeThreadChannelID(parent, '200'),
        threadChannelType: ChannelTypeThread,
        replyCount: 3,
        lastReplySeq: 3,
        lastReply: makeReply({ messageID: '603', messageSeq: 3, content: new MessageText('Server latest') }),
    }])
    assert.ok(merged['100'])
    assert.equal(merged['987654321'], undefined)
    assert.equal(merged['200'].replyCount, 3)

    // Ignore wrong parent, non-thread, Wait, or noPersist
    assert.equal(applyRealtimeThreadMessage(merged, parent, makeReply({ channel: parent })), merged)
    assert.equal(applyRealtimeThreadMessage(merged, new Channel('other-room', ChannelTypeGroup), makeReply()), merged)
    assert.equal(applyRealtimeThreadMessage(merged, parent, makeReply({ status: MessageStatus.Wait })), merged)
    const transient = makeReply()
    transient.header.noPersist = true
    assert.equal(applyRealtimeThreadMessage(merged, parent, transient), merged)

    // Apply realtime reply for 987654321 and deduplicate repeat delivery/ack
    const r1 = makeReply({ messageID: '701', clientMsgNo: 'c-701', messageSeq: 1, content: new MessageText('Hello thread') })
    const afterR1 = applyRealtimeThreadMessage(merged, parent, r1)
    assert.equal(afterR1['987654321']?.replyCount, 1)
    assert.equal(afterR1['987654321']?.lastReplySeq, 1)
    assert.equal(threadSummaryDigest(afterR1['987654321']?.lastReply), 'Hello thread')

    const afterDuplicate = applyRealtimeThreadMessage(afterR1, parent, r1)
    assert.equal(afterDuplicate['987654321']?.replyCount, 1)

    const r2 = makeReply({ messageID: '702', clientMsgNo: 'c-702', messageSeq: 2, content: new MessageText('Second reply') })
    const afterR2 = applyRealtimeThreadMessage(afterDuplicate, parent, r2)
    assert.equal(afterR2['987654321']?.replyCount, 2)
    assert.equal(afterR2['987654321']?.lastReplySeq, 2)
    assert.equal(afterR2['987654321']?.lastReply?.messageID, '702')

    // Editing an older reply must not overwrite lastReply
    const editedOlder = makeReply({ messageID: '701', messageSeq: 1, content: new MessageText('Edited older') })
    const afterOlderEdit = applyThreadReplyEdit(afterR2, parent, editedOlder)
    assert.equal(threadSummaryDigest(afterOlderEdit['987654321']?.lastReply), 'Second reply')

    // Editing the latest reply updates lastReply in place
    const editedLatest = makeReply({ messageID: '702', messageSeq: 2, content: new MessageText('Edited second') })
    const afterLatestEdit = applyThreadReplyEdit(afterOlderEdit, parent, editedLatest)
    assert.equal(threadSummaryDigest(afterLatestEdit['987654321']?.lastReply), 'Edited second')
})

test('collectThreadSummaries deduplicates, skips invalid IDs, and batches into chunks <= 100', async () => {
    const emptyCalls: string[][] = []
    assert.deepEqual(await collectThreadSummaries(['', '0', 'invalid'], async batch => {
        emptyCalls.push(batch)
        return []
    }), [])
    assert.equal(emptyCalls.length, 0)

    const ids: string[] = []
    for (let i = 1; i <= 205; i++) ids.push(String(i))
    ids.push('1', '2', '0', 'bad')

    const batches: string[][] = []
    const results = await collectThreadSummaries(ids, async batch => {
        batches.push(batch)
        return batch.slice(0, 1).map(rootMessageID => ({
            rootMessageID,
            threadChannelID: `t1/2/${rootMessageID}/dGVhbS1yb29t`,
            threadChannelType: ChannelTypeThread,
            replyCount: 1,
            lastReplySeq: 1,
        }))
    })
    assert.deepEqual(batches.map(b => b.length), [100, 100, 5])
    assert.equal(results.length, 3)

    await assert.rejects(
        collectThreadSummaries(['10'], async () => { throw new Error('network down') }),
        { message: 'network down' },
    )
})

test('threadSummaryDigest handles text, custom/non-text, and empty messages safely', () => {
    assert.equal(threadSummaryDigest(undefined, '[Message]'), '[Message]')
    assert.equal(threadSummaryDigest(makeReply({ content: new MessageText('  hi there  ') }), '[Message]'), 'hi there')
    const custom = makeReply({ content: Object.assign(new MessageContent(), { contentType: 55 }) })
    assert.equal(threadSummaryDigest(custom, '[Message]'), '[Message]')
})
