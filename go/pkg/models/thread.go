package models

import (
	"sort"
	"strings"
	"sync"
)

type MessageSubThread struct {
	Key      string     `json:"key"`       // e.g. "sub_re:_general" or "sub_direct"
	Title    string     `json:"title"`     // e.g. "Re: general" or "Direct Messages"
	IsFolded bool       `json:"is_folded"` // folding state of this subthread
	Messages []*Message `json:"messages"`  // sorted messages
	mu       sync.RWMutex
}

func NewMessageSubThread(key, title string) *MessageSubThread {
	return &MessageSubThread{
		Key:      key,
		Title:    title,
		IsFolded: false,
		Messages: make([]*Message, 0),
	}
}

func (sub *MessageSubThread) AddMessage(msg *Message) bool {
	if msg == nil {
		return false
	}
	sub.mu.Lock()
	defer sub.mu.Unlock()

	for i, m := range sub.Messages {
		if m.ID == msg.ID && msg.ID != "" {
			sub.Messages[i] = msg
			return false
		}
		sameAuthor := (m.FromPK != "" && m.FromPK == msg.FromPK) || (m.From != "" && m.From == msg.From)
		sameBody := (m.Body == msg.Body)
		if sameAuthor {
			if strings.HasPrefix(m.Body, "[Ratchet Decryption Error:") && !strings.HasPrefix(msg.Body, "[Ratchet Decryption Error:") {
				sub.Messages[i] = msg
				return false
			}
			if !strings.HasPrefix(m.Body, "[Ratchet Decryption Error:") && strings.HasPrefix(msg.Body, "[Ratchet Decryption Error:") {
				return false
			}
			diff := m.TS - msg.TS
			if diff < 0 {
				diff = -diff
			}
			isPendingMatch := ((strings.HasPrefix(m.ID, "pending_") || strings.HasPrefix(m.ID, "eph_sent_")) && !strings.HasPrefix(msg.ID, "pending_") && !strings.HasPrefix(msg.ID, "eph_sent_") && msg.ID != "") ||
				((strings.HasPrefix(msg.ID, "pending_") || strings.HasPrefix(msg.ID, "eph_sent_")) && !strings.HasPrefix(m.ID, "pending_") && !strings.HasPrefix(m.ID, "eph_sent_") && m.ID != "") ||
				(m.ID == "" || msg.ID == "")
			if isPendingMatch && diff <= 30 && sameBody && m.Body != "" {
				if msg.Status == "sent" && m.Status != "sent" {
					m.Status = "sent"
				}
				if m.ID == "" && msg.ID != "" {
					m.ID = msg.ID
				}
				return false
			}
		}
	}
	sub.Messages = append(sub.Messages, msg)
	sort.SliceStable(sub.Messages, func(i, j int) bool {
		if sub.Messages[i].TS != sub.Messages[j].TS {
			return sub.Messages[i].TS < sub.Messages[j].TS
		}
		return sub.Messages[i].ID < sub.Messages[j].ID
	})
	return true
}

func (sub *MessageSubThread) GetMessages() []*Message {
	sub.mu.RLock()
	defer sub.mu.RUnlock()
	res := make([]*Message, len(sub.Messages))
	copy(res, sub.Messages)
	return res
}

func (sub *MessageSubThread) GetMessagesUnsafe() []*Message {
	return sub.Messages
}

func (sub *MessageSubThread) HasMessage(msgID string) bool {
	if msgID == "" {
		return false
	}
	sub.mu.RLock()
	defer sub.mu.RUnlock()
	for _, m := range sub.Messages {
		if m != nil && m.ID == msgID {
			return true
		}
	}
	return false
}

func (sub *MessageSubThread) Count() int {
	sub.mu.RLock()
	defer sub.mu.RUnlock()
	return len(sub.Messages)
}

func (sub *MessageSubThread) HasUnread(readEvents map[string]bool, myPK ...string) bool {
	return sub.GetUnreadCount(readEvents, myPK...) > 0
}

func (sub *MessageSubThread) GetUnreadCount(readEvents map[string]bool, myPK ...string) int {
	sub.mu.RLock()
	defer sub.mu.RUnlock()
	unread := 0
	for _, m := range sub.Messages {
		if m != nil && m.ID != "" {
			if readEvents != nil && readEvents[m.ID] {
				continue
			}
			unread++
		}
	}
	return unread
}

func (sub *MessageSubThread) GetRootMessage() *Message {
	sub.mu.RLock()
	defer sub.mu.RUnlock()
	if len(sub.Messages) == 0 {
		return nil
	}
	return sub.Messages[0]
}

func (sub *MessageSubThread) GetLastMessage() *Message {
	sub.mu.RLock()
	defer sub.mu.RUnlock()
	if len(sub.Messages) == 0 {
		return nil
	}
	return sub.Messages[len(sub.Messages)-1]
}

type MessageThread struct {
	Key           string                       `json:"key"`
	ThreadType    string                       `json:"thread_type"` // "echomail", "group_chat", "peer_chat"
	Title         string                       `json:"title"`
	PeerPK        string                       `json:"peer_pk,omitempty"`
	IsFolded      bool                         `json:"is_folded"`
	IsPinned      bool                         `json:"is_pinned"`
	Messages      []*Message                   `json:"messages"`
	SubThreads    map[string]*MessageSubThread `json:"sub_threads,omitempty"`
	SubThreadKeys []string                     `json:"sub_thread_keys,omitempty"`
	mu            sync.RWMutex
}

func NewMessageThread(key, threadType, title string) *MessageThread {
	isFolded := (threadType != "peer_chat")
	return &MessageThread{
		Key:           key,
		ThreadType:    threadType,
		Title:         title,
		IsFolded:      isFolded,
		Messages:      make([]*Message, 0),
		SubThreads:    make(map[string]*MessageSubThread),
		SubThreadKeys: make([]string, 0),
	}
}

func (th *MessageThread) AddMessage(msg *Message) bool {
	if msg == nil {
		return false
	}
	th.mu.Lock()
	defer th.mu.Unlock()

	for i, m := range th.Messages {
		if m.ID == msg.ID && msg.ID != "" {
			th.Messages[i] = msg
			return false
		}
		sameAuthor := (m.FromPK != "" && m.FromPK == msg.FromPK) || (m.From != "" && m.From == msg.From)
		sameBody := (m.Body == msg.Body)
		if sameAuthor {
			if strings.HasPrefix(m.Body, "[Ratchet Decryption Error:") && !strings.HasPrefix(msg.Body, "[Ratchet Decryption Error:") {
				th.Messages[i] = msg
				return false
			}
			if !strings.HasPrefix(m.Body, "[Ratchet Decryption Error:") && strings.HasPrefix(msg.Body, "[Ratchet Decryption Error:") {
				return false
			}
			diff := m.TS - msg.TS
			if diff < 0 {
				diff = -diff
			}
			isPendingMatch := ((strings.HasPrefix(m.ID, "pending_") || strings.HasPrefix(m.ID, "eph_sent_") || strings.HasPrefix(m.ID, "relay_echo_")) && !strings.HasPrefix(msg.ID, "pending_") && !strings.HasPrefix(msg.ID, "eph_sent_") && !strings.HasPrefix(msg.ID, "relay_echo_") && msg.ID != "") ||
				((strings.HasPrefix(msg.ID, "pending_") || strings.HasPrefix(msg.ID, "eph_sent_") || strings.HasPrefix(msg.ID, "relay_echo_")) && !strings.HasPrefix(m.ID, "pending_") && !strings.HasPrefix(m.ID, "eph_sent_") && !strings.HasPrefix(m.ID, "relay_echo_") && m.ID != "") ||
				(m.ID == "" || msg.ID == "")
			isDuplicate := (isPendingMatch && diff <= 30) || (th.ThreadType != "peer_chat" && !msg.IsE2E && diff <= 10)
			if isDuplicate && sameBody && m.Body != "" {
				if msg.IsGroupChat && !m.IsGroupChat {
					th.Messages[i] = msg
				}
				if msg.Status == "sent" && m.Status != "sent" {
					m.Status = "sent"
				}
				if m.ID == "" && msg.ID != "" {
					m.ID = msg.ID
				}
				return false
			}
		}
	}
	th.Messages = append(th.Messages, msg)

	// Sort chronologically by Timestamp (ascending), breaking ties by ID
	sort.SliceStable(th.Messages, func(i, j int) bool {
		if th.Messages[i].TS != th.Messages[j].TS {
			return th.Messages[i].TS < th.Messages[j].TS
		}
		return th.Messages[i].ID < th.Messages[j].ID
	})
	return true
}

func (th *MessageThread) AddMessageToSubThread(subKey, subTitle string, msg *Message) bool {
	if msg == nil {
		return false
	}
	th.mu.Lock()
	if th.SubThreads == nil {
		th.SubThreads = make(map[string]*MessageSubThread)
	}
	sub, exists := th.SubThreads[subKey]
	if !exists {
		sub = NewMessageSubThread(subKey, subTitle)
		th.SubThreads[subKey] = sub
		th.SubThreadKeys = append(th.SubThreadKeys, subKey)
	} else if sub.Title == "" && subTitle != "" {
		sub.Title = subTitle
	}
	th.mu.Unlock()

	subAdded := sub.AddMessage(msg)
	thAdded := th.AddMessage(msg)
	return subAdded || thAdded
}

func (th *MessageThread) GetSubThreads() []*MessageSubThread {
	th.mu.RLock()
	defer th.mu.RUnlock()
	res := make([]*MessageSubThread, 0, len(th.SubThreadKeys))
	for _, k := range th.SubThreadKeys {
		if s, ok := th.SubThreads[k]; ok && s != nil {
			res = append(res, s)
		}
	}
	return res
}

func (th *MessageThread) Count() int {
	th.mu.RLock()
	defer th.mu.RUnlock()
	return len(th.Messages)
}

func (th *MessageThread) GetRootMessage() *Message {
	th.mu.RLock()
	defer th.mu.RUnlock()
	if len(th.Messages) == 0 {
		return nil
	}
	return th.Messages[0]
}

func (th *MessageThread) GetLastMessage() *Message {
	th.mu.RLock()
	defer th.mu.RUnlock()
	if len(th.Messages) == 0 {
		return nil
	}
	return th.Messages[len(th.Messages)-1]
}

func (th *MessageThread) HasUnread(readEvents map[string]bool, myPK ...string) bool {
	return th.GetUnreadCount(readEvents, myPK...) > 0
}

func (th *MessageThread) GetUnreadCount(readEvents map[string]bool, myPK ...string) int {
	th.mu.RLock()
	defer th.mu.RUnlock()
	unread := 0
	for _, m := range th.Messages {
		if m != nil && m.ID != "" {
			if readEvents != nil && readEvents[m.ID] {
				continue
			}
			unread++
		}
	}
	return unread
}

func (th *MessageThread) BuildOwnMsgIDMap(myPKHex, myNick string) (map[string]bool, bool) {
	th.mu.RLock()
	defer th.mu.RUnlock()
	ownIDs := make(map[string]bool)
	hasOwn := false
	for _, m := range th.Messages {
		if m == nil {
			continue
		}
		isOwn := (myPKHex != "" && strings.EqualFold(m.FromPK, myPKHex)) ||
			(myNick != "" && !strings.EqualFold(myNick, "All") && strings.EqualFold(m.From, myNick) && (m.FromPK == "" || strings.EqualFold(m.FromPK, myPKHex)))
		if isOwn {
			hasOwn = true
			if m.ID != "" {
				ownIDs[m.ID] = true
			}
		}
	}
	return ownIDs, hasOwn
}

func (th *MessageThread) GetUnreadReplyToMeCount(readEvents map[string]bool, myPKHex, myNpub, myNick string) (unreadToMe int, anyToMe bool, hasOwn bool) {
	ownIDs, hasOwn := th.BuildOwnMsgIDMap(myPKHex, myNick)
	th.mu.RLock()
	defer th.mu.RUnlock()
	for _, m := range th.Messages {
		if m == nil {
			continue
		}
		if m.IsReplyToUser(myPKHex, myNpub, myNick, ownIDs) {
			anyToMe = true
			if m.ID != "" && (readEvents == nil || !readEvents[m.ID]) {
				unreadToMe++
			}
		}
	}
	return unreadToMe, anyToMe, hasOwn
}

func (th *MessageThread) GetLastTimestamp() int64 {
	th.mu.RLock()
	defer th.mu.RUnlock()
	if len(th.Messages) == 0 {
		return 0
	}
	return th.Messages[len(th.Messages)-1].TS
}

// Tree item for TUI rendering
type VisibleTreeItem struct {
	ItemType      string            // "thread_root", "peer_root", "subthread_root", "thread_reply"
	Thread        *MessageThread
	SubThread     *MessageSubThread
	Msg           *Message
	Count         int
	UnreadCount   int
	IsFolded      bool
	IsUnread      bool
	IsLastReply   bool
	Depth         int
	Title         string
	HasChildren   bool
	IsPinned      bool
	FormattedLine string // Pre-formatted line for ultra-fast list rendering without per-frame string allocations
}

func (th *MessageThread) GetMessages() []*Message {
	th.mu.RLock()
	defer th.mu.RUnlock()
	res := make([]*Message, len(th.Messages))
	copy(res, th.Messages)
	return res
}

func (th *MessageThread) GetMessagesUnsafe() []*Message {
	return th.Messages
}

func (th *MessageThread) HasMessage(msgID string) bool {
	if msgID == "" {
		return false
	}
	th.mu.RLock()
	defer th.mu.RUnlock()
	for _, m := range th.Messages {
		if m != nil && m.ID == msgID {
			return true
		}
	}
	return false
}
