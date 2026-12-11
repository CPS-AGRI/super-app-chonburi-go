package facebook

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestValidateFacebookURL(t *testing.T) {
	validURLs := []string{
		"https://www.facebook.com/chonburipao/posts/123456789",
		"https://facebook.com/chonburipao/posts/pfbid0xyz",
		"https://m.facebook.com/story.php?story_fbid=123&id=456",
		"https://web.facebook.com/permalink.php?story_fbid=123",
		"https://fb.watch/xyz123/",
	}

	for _, u := range validURLs {
		parsed, err := ValidateFacebookURL(u)
		assert.NoError(t, err, "URL should be valid: "+u)
		assert.NotNil(t, parsed)
	}

	invalidURLs := []string{
		"",
		"not-a-url",
		"ftp://facebook.com/test",
		"https://google.com/test",
		"https://phishing-facebook.com/test",
		"http://127.0.0.1:8080/test",
		"http://192.168.1.1/test",
	}

	for _, u := range invalidURLs {
		parsed, err := ValidateFacebookURL(u)
		assert.Error(t, err, "URL should be rejected: "+u)
		assert.Nil(t, parsed)
	}
}

func TestParseHTMLContent(t *testing.T) {
	sampleHTML := `
<!DOCTYPE html>
<html>
<head>
	<meta property="og:title" content="อบจ.ชลบุรี จัดประชุมใหญ่สามัญประจำปี 2569" />
	<meta property="og:description" content="วันนี้เวลา 09.00 น. ณ ห้องประชุม อบจ.ชลบุรี ได้มีการจัดประชุมใหญ่เพื่อวางแผนพัฒนาจังหวัด..." />
	<meta property="og:image" content="https://scontent.fbcdn.net/v/t39.30808-6/cover_primary_n.jpg?stp=dst-jpg&oe=123" />
	<script type="application/ld+json">
	{
		"@context": "https://schema.org",
		"@type": "SocialMediaPosting",
		"articleBody": "วันนี้เวลา 09.00 น. ณ ห้องประชุม อบจ.ชลบุรี ได้มีการจัดประชุมใหญ่เพื่อวางแผนพัฒนาจังหวัดอย่างยั่งยืน โดยมีประชาชนและผู้แทนเข้าร่วมกว่า 500 ท่าน",
		"datePublished": "2026-11-20T09:00:00+07:00"
	}
	</script>
</head>
<body>
	<script>
	var relayData = {
		"photo2": "https:\/\/scontent.fbcdn.net\/v\/t39.30808-6\/photo2_album_n.jpg?oe=123&_nc_cat=101",
		"photo3": "https:\/\/scontent.fbcdn.net\/v\/t39.30808-6\/photo3_album_n.jpg?oe=123&_nc_cat=102",
		"photo4": "https:\/\/scontent.fbcdn.net\/v\/t39.30808-6\/photo4_album_n.jpg?oe=123&_nc_cat=103",
		"avatar_ignored": "https:\/\/scontent.fbcdn.net\/p50x50\/avatar.jpg"
	};
	</script>
</body>
</html>
`
	post := parseHTMLContent(sampleHTML, "https://facebook.com/test")
	assert.NotNil(t, post)
	// User requirement: Title must be empty for user to type manually
	assert.Equal(t, "", post.Title)
	assert.Contains(t, post.Content, "จัดประชุมใหญ่เพื่อวางแผนพัฒนาจังหวัดอย่างยั่งยืน")
	assert.NotNil(t, post.PostedDate)

	// Ensure 4 images extracted in exact sequence
	assert.GreaterOrEqual(t, len(post.ImageURLs), 4)
	assert.Contains(t, post.ImageURLs[0], "cover_primary")
	assert.Contains(t, post.ImageURLs[1], "photo2_album")
	assert.Contains(t, post.ImageURLs[2], "photo3_album")
	assert.Contains(t, post.ImageURLs[3], "photo4_album")
}

func TestEmojiSurrogateDecoding(t *testing.T) {
	// \ud83d\udcab is 💫, \ud83c\udf1f is 🌟
	sampleWithEmoji := `
<!DOCTYPE html>
<html>
<body>
	<script>
	var data = {"text":"\ud83d\udcab\u0e27\u0e31\u0e19\u0e1e\u0e24\u0e2b\u0e31\u0e2a\u0e1a\u0e14\u0e35\u0e17\u0e35\u0e48 20 \u0e1e\u0e24\u0e28\u0e08\u0e34\u0e01\u0e32\u0e22\u0e19 2569 \u0e04\u0e38\u0e13\u0e1b\u0e25\u0e38\u0e49\u0e21 \u0e19\u0e32\u0e22\u0e01\u0e2d\u0e07\u0e04\u0e4c\u0e01\u0e32\u0e23\u0e1a\u0e23\u0e34\u0e2b\u0e32\u0e23\u0e2a\u0e48\u0e27\u0e19\u0e08\u0e31\u0e07\u0e2b\u0e27\u0e31\u0e14\u0e0a\u0e25\u0e1a\u0e38\u0e23\u0e35 \u0e25\u0e07\u0e1e\u0e37\u0e49\u0e19\u0e17\u0e35\u0e48\u0e15\u0e23\u0e27\u0e08\u0e40\u0e22\u0e35\u0e48\u0e22\u0e21"};
	</script>
</body>
</html>
`
	post := parseHTMLContent(sampleWithEmoji, "https://facebook.com/test")
	assert.NotNil(t, post)
	assert.Contains(t, post.Content, "💫วันพฤหัสบดีที่")
	assert.NotContains(t, post.Content, "\ufffd")
}
