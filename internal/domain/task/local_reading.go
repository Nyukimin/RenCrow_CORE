package task

import (
	"hash/fnv"

	modulecore "github.com/Nyukimin/RenCrow_CORE/modules/core"
)

// The title is also the durable edition key. Keep published entries readable
// across restarts and catalog additions. Assignment never implies completion.
const localReadingModule = "agent_activity.local_reading"

const BookshelfReadingModule = "agent_activity.bookshelf"

// IsBookshelfReading identifies a stable edition and section selected by the
// bookshelf. A task's human-readable title can be shared by multiple editions.
func (t Task) IsBookshelfReading() bool {
	return t.ModuleID == BookshelfReadingModule && t.ReadingEdition != "" && t.ReadingUnit != ""
}

var localReadings = [...]struct{ title, text string }{
	{"俳句を読む・松尾芭蕉「古池や」", "古池や蛙飛びこむ水の音"},
	{"俳句を読む・松尾芭蕉「夏草や」", "夏草や兵どもが夢の跡"},
	{"俳句を読む・松尾芭蕉「閑さや」", "閑さや岩にしみ入る蝉の声"},
	{"俳句を読む・与謝蕪村「菜の花や」", "菜の花や月は東に日は西に"},
	{"俳句を読む・与謝蕪村「春の海」", "春の海ひねもすのたりのたりかな"},
	{"俳句を読む・小林一茶「やせ蛙」", "やせ蛙まけるな一茶これにあり"},
	{"俳句を読む・小林一茶「雀の子」", "雀の子そこのけそこのけ御馬が通る"},
	{"俳句を読む・正岡子規「柿くへば」", "柿くへば鐘が鳴るなり法隆寺"},
}

// NewLocalReadingActivity assigns a specific text that ships with CORE and
// needs no external service to obtain. A higher-priority assignment can
// supersede it through the normal passive-activity handoff.
func NewLocalReadingActivity(actorID string, taskID modulecore.TaskID) (Task, ActivityMetadata) {
	h := fnv.New32a()
	_, _ = h.Write([]byte(taskID))
	reading := localReadings[h.Sum32()%uint32(len(localReadings))]
	draft := Task{
		TaskID: taskID, Title: reading.title, ModuleID: localReadingModule, Assignee: actorID,
		Route: RouteGeneral, Priority: PriorityLow, InterruptPolicy: InterruptSilent, ReadOnly: true,
	}
	return draft, ActivityMetadata{
		Kind: ActivityKindHobby, Label: "reading", Phase: "assigned", Passive: true,
		Participants: []ActivityParticipant{{ActorID: actorID}},
	}
}

// LocalReadingText resolves a saved assignment, independently of how a new
// title would be chosen today.
func LocalReadingText(task Task) (string, bool) {
	if task.ModuleID == localReadingModule {
		for _, reading := range localReadings {
			if reading.title == task.Title {
				return reading.text, true
			}
		}
	}
	return "", false
}
