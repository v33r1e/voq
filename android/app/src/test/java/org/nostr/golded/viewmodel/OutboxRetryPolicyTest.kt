package org.nostr.golded.viewmodel

import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class OutboxRetryPolicyTest {

    @Test
    fun cancelledOutgoingTransferCanRetryOnlyWhenSourceFileExists() {
        assertTrue(OutboxRetryPolicy.canRetryOutgoingTransfer("CANCELLED", "/data/outbox/v.mp4", true))
        assertTrue(OutboxRetryPolicy.canRetryOutgoingTransfer("canceled", "/data/outbox/v.mp4", true))
        assertFalse(OutboxRetryPolicy.canRetryOutgoingTransfer("CANCELLED", "/data/outbox/v.mp4", false))
        assertFalse(OutboxRetryPolicy.canRetryOutgoingTransfer("CANCELLED", "", true))
    }

    @Test
    fun pendingAndErrorTransfersCanRetryAndDisplayErrors() {
        assertTrue(OutboxRetryPolicy.canRetryOutgoingTransfer("PENDING", "", false))
        assertTrue(OutboxRetryPolicy.canRetryOutgoingTransfer("ERROR", "", false))
        assertFalse(OutboxRetryPolicy.canRetryOutgoingTransfer("COMPLETED", "/data/v.mp4", true))
        assertFalse(OutboxRetryPolicy.canRetryOutgoingTransfer("TRANSFERRING", "/data/v.mp4", true))

        assertTrue(OutboxRetryPolicy.shouldDisplayErrorMessage("PENDING", "Blossom blocked"))
        assertTrue(OutboxRetryPolicy.shouldDisplayErrorMessage("ERROR", "RELAY_MEDIA_SIZE_LIMIT_EXCEEDED"))
        assertFalse(OutboxRetryPolicy.shouldDisplayErrorMessage("PENDING", ""))
        assertFalse(OutboxRetryPolicy.shouldDisplayErrorMessage("COMPLETED", "old error"))
    }
}
