# Run once with a JSON object containing the initial administrator email and password on stdin.
require 'json'

login = JSON.parse(STDIN.read)
email = login.fetch('email')
public_token = File.read('/app/public/contact.html')[/websiteToken: '([A-Za-z0-9_]+)'/, 1]
raise 'Missing public website token in the visitor page' unless public_token

ActiveRecord::Base.transaction do
  user = User.find_by(email: email)
  if user
    raise 'Existing login does not match this installation' unless user.is_a?(SuperAdmin) && user.valid_password?(login.fetch('password'))
    account = user.accounts.find_by!(name: '星域客服')
  else
    raise 'Initial setup requires an empty installation' if User.exists? || Account.exists?
    user, account = AccountBuilder.new(
      account_name: '星域客服', email: email, user_full_name: '客服管理员',
      user_password: login.fetch('password'), confirmed: true, super_admin: true
    ).perform
  end

  account.update!(locale: 'zh_CN')
  channel = Channel::WebWidget.find_or_initialize_by(website_token: public_token)
  if channel.new_record?
    channel.update!(account: account, website_url: 'https://travelig.vip',
                    widget_color: '#2558a7', welcome_title: '星域在线客服',
                    welcome_tagline: '请告诉我们您遇到了什么问题。', continuity_via_email: false)
  end
  raise 'Website inbox belongs to another account' unless channel.account_id == account.id

  inbox = channel.inbox || Inbox.create!(account: account, channel: channel, name: '网站在线客服', timezone: 'Asia/Shanghai')
  InboxMember.find_or_create_by!(inbox: inbox, user: user)
end
Redis::Alfred.delete(Redis::Alfred::CHATWOOT_INSTALLATION_ONBOARDING)
puts 'Chatwoot administrator and website inbox ready.'
