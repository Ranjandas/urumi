# Security policy

## Report a problem

Please don't open a public issue. Open the repository's **Security** tab and select **Report a vulnerability**. Only the maintainers can see your report.

Say which version you use (`urumi version`), what an attacker could do, and how to reproduce it. Only the latest release gets security fixes.

## What Urumi protects

| Part | Trusted? | What that means |
| --- | --- | --- |
| An exam pack | After you say you trust its source and start it | Its scripts run as you, on your computer. Nothing in it runs before that. |
| A driver plugin | Yes | It is a program you installed. |
| Lab content, such as web pages and terminal output | No | It must not control Urumi or read your other files through it. |
| Other websites and programs that open local ports | No | They must not use Urumi's API or web tabs. |
| Other users of the computer | No | They must not read your attempts, or use your Urumi. |
| The person taking the exam | Not an attacker | Urumi is for practice. Someone with the pack can read its answers. |

Breaking one of the rules marked "must not" is a security problem. So is a pack running anything before you start it, or a secret that a pack marks as secret showing up in a report.

A trusted pack that harms your computer, or someone cheating in their own practice exam, is not a problem Urumi can prevent.

## Accepted advisories

Scanners may report these. They don't affect Urumi.

| Advisory | Why it is accepted | Until |
| --- | --- | --- |
| [GHSA-hrxw-jjj6-2g2j](https://github.com/advisories/GHSA-hrxw-jjj6-2g2j), [GHSA-qm7q-q8h9-jg8q](https://github.com/advisories/GHSA-qm7q-q8h9-jg8q) (DOMPurify in Monaco) | Both need the `SAFE_FOR_TEMPLATES` option. Monaco never turns it on. Monaco ships its own copy, so overriding the package would only hide the warning. | Monaco ships DOMPurify 3.5.0 or later |
