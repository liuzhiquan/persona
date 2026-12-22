package strength

import (
	"math"
	"sort"
	"time"
)

// BuildReport aggregates active working sets. Warm-up sets and tombstoned sets
// never contribute to volume, reps or estimated one-rep maxima. Workout headers
// are counted separately so a workout with no visible working set still counts.
func BuildReport(workoutID WorkoutID, from, until time.Time, workouts []Workout, sets []Set, exercises []Exercise) Report {
	names := make(map[ExerciseID]string, len(exercises))
	for _, exercise := range exercises {
		names[exercise.ID] = exercise.Name
	}
	groups := make(map[ExerciseID]*ExerciseReport)
	report := Report{WorkoutID: workoutID, From: from, Until: until, Workouts: len(workouts)}
	for _, set := range sets {
		if set.DeletedAt != nil || set.Warmup {
			continue
		}
		report.Sets++
		report.Reps += set.Reps
		volume := set.WeightKg * float64(set.Reps)
		report.VolumeKg += volume
		group := groups[set.ExerciseID]
		if group == nil {
			group = &ExerciseReport{ExerciseID: set.ExerciseID, Name: names[set.ExerciseID]}
			groups[set.ExerciseID] = group
		}
		group.Sets++
		group.Reps += set.Reps
		group.VolumeKg += volume
		if set.WeightKg > group.BestWeightKg {
			group.BestWeightKg = set.WeightKg
		}
		if oneRM := estimateOneRM(set.WeightKg, set.Reps); oneRM > group.EstimatedOneRMKg {
			group.EstimatedOneRMKg = oneRM
		}
	}
	report.VolumeKg = round1(report.VolumeKg)
	report.Exercises = make([]ExerciseReport, 0, len(groups))
	for _, group := range groups {
		group.VolumeKg = round1(group.VolumeKg)
		group.BestWeightKg = round1(group.BestWeightKg)
		group.EstimatedOneRMKg = round1(group.EstimatedOneRMKg)
		report.Exercises = append(report.Exercises, *group)
	}
	sort.Slice(report.Exercises, func(i, j int) bool {
		if report.Exercises[i].VolumeKg != report.Exercises[j].VolumeKg {
			return report.Exercises[i].VolumeKg > report.Exercises[j].VolumeKg
		}
		if report.Exercises[i].Name != report.Exercises[j].Name {
			return report.Exercises[i].Name < report.Exercises[j].Name
		}
		return report.Exercises[i].ExerciseID < report.Exercises[j].ExerciseID
	})
	return report
}

func estimateOneRM(weight float64, reps int) float64 {
	if reps <= 0 {
		return 0
	}
	if reps == 1 {
		return weight
	}
	return weight * (1 + float64(reps)/30)
}

func round1(value float64) float64 {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return 0
	}
	return math.Round(value*10) / 10
}
