# The Homebrew formula for mash. This repo is its own tap, so there is no
# separate homebrew-mash repo; the price is giving the URL when tapping:
#
#   brew tap upsertco/mash https://github.com/upsertco/mash
#   brew install upsertco/mash/mash
#
# It builds a release from source, from the release's git tag and not its
# tarball: `mash --version` reads the version Go records from the tag, and
# a tarball has no tag to read.
#
# Never edit the tag and revision by hand. After each release, the "Homebrew
# formula" job in .github/workflows/ci.yml rewrites both with
# .github/point-formula.sh and commits the result to main.
class Mash < Formula
  desc "Terminal launchpad for Linear issues"
  homepage "https://github.com/upsertco/mash"
  url "https://github.com/upsertco/mash.git",
      tag:      "v0.3.0",
      revision: "f76abd7bff5d1fac253412d71004b7401073af9c"
  license "MIT"

  depends_on "go" => :build

  def install
    system "go", "build", *std_go_args, "./cmd/mash"
  end

  test do
    assert_match "mash #{version}", shell_output("#{bin}/mash --version")
  end
end
