package worker

import "time"

func validDate(value string) bool {
	_, err := time.Parse("2006-01-02", value)
	return err == nil
}

func todayDate() string {
	location, err := time.LoadLocation("Asia/Tokyo")
	if err != nil {
		location = time.UTC
	}
	return time.Now().In(location).Format("2006-01-02")
}
